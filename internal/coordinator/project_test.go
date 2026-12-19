package coordinator_test

import (
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gciwog/internal/coordinator"
	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
	"gciwog/internal/store"
)

const otherCI = `
build: {script: [b], artifacts: {paths: [a.txt]}}
secret: {script: [s], artifacts: {paths: [a.txt]}}
`

const consumerCI = "use: {script: [x], needs: [{project: acme/other, job: build, ref: main, artifacts: true}]}\n"

type proj struct {
	t   *testing.T
	srv *coordinator.Server
	f   *fakeForge
	r   runner
	n   int // pipelines so far
}

func (p *proj) push(repo, ref string, author *forge.Author) {
	p.f.mu.Lock()
	p.f.event = &forge.Event{Repo: repo, Ref: ref, Sha: "abc123", Author: author}
	p.f.mu.Unlock()
	p.r.do("POST", "/hooks/fake", "", nil, nil)
	p.n++
	waitReady(p.t, p.srv, p.n)
}

// run takes the jobs of the newest pipeline and finishes them as states say, uploading an artifact for each success.
func (p *proj) run(states ...string) []*takenJob {
	var out []*takenJob
	for _, st := range states {
		j := p.r.take()
		if j == nil {
			p.t.Fatal("no job to run")
		}
		if st == "success" {
			upload(p.r, j, "a.txt")
		}
		p.r.finish(j, st)
		out = append(out, j)
	}
	return out
}

func (p *proj) state(job string) (state string) {
	p.srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) {
		if j := ps[len(ps)-1].Job(job); j != nil {
			state = j.State
		}
	})
	return
}

func (p *proj) lastTrace(job string) (tr string) {
	p.srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) { tr = string(ps[len(ps)-1].Job(job).Trace) })
	return
}

func newProj(t *testing.T, consumer string) *proj {
	f := &fakeForge{config: consumer, files: map[string]string{"acme/other:.gitlab-ci.yml": otherCI}}
	srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
	return &proj{t: t, srv: srv, f: f, r: runner{t, ts.URL, newRunner(t, srv, nil, true)}}
}

func TestNeedsProjectLatestSuccessAndToken(t *testing.T) {
	p := newProj(t, consumerCI)
	p.push("acme/other", "main", nil)
	first := p.run("success", "success") // build, secret
	p.push("acme/other", "main", nil)
	p.run("failed", "failed") // newer, but not successful
	p.push("acme/other", "dev", nil)
	p.run("success", "success") // another ref
	p.push("acme/app", "main", nil)

	use := p.r.take()
	if use == nil || len(use.Dependencies) != 1 || use.Dependencies[0].ID != first[0].ID {
		t.Fatalf("dependencies: %+v", use)
	}
	d := use.Dependencies[0]
	if resp := p.r.do("GET", "/api/v4/jobs/"+itoa(d.ID)+"/artifacts", d.Token, nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("download: %d", resp.StatusCode)
	}
	// The token reaches the job it needs and nothing else of that project, nor the other refs.
	for name, id := range map[string]int64{"other job": first[1].ID, "failed run": first[0].ID + 2, "other ref": first[0].ID + 4} {
		if resp := p.r.do("GET", "/api/v4/jobs/"+itoa(id)+"/artifacts", use.Token, nil, nil); resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s: %d", name, resp.StatusCode)
		}
	}
	// A job that does not need anything gets nothing.
	if resp := p.r.do("GET", "/api/v4/jobs/"+itoa(first[0].ID)+"/artifacts", first[1].Token, nil, nil); resp.StatusCode != http.StatusForbidden {
		t.Errorf("finished job token: %d", resp.StatusCode)
	}
}

func TestNeedsProjectNoSuccessfulRun(t *testing.T) {
	p := newProj(t, consumerCI)
	p.push("acme/other", "main", nil)
	p.run("failed", "success")
	p.push("acme/app", "main", nil)
	if j := p.r.take(); j != nil {
		t.Fatalf("started: %+v", j)
	}
	if st := p.state("use"); st != "failed" || !strings.Contains(p.lastTrace("use"), "no successful run") {
		t.Fatalf("state %s, trace %q", st, p.lastTrace("use"))
	}
}

func TestNeedsProjectExpiredArtifacts(t *testing.T) {
	p := newProj(t, consumerCI)
	p.push("acme/other", "main", nil)
	p.run("success", "success")
	p.srv.ExpireArtifacts(time.Now().Add(365 * 24 * time.Hour))
	p.push("acme/app", "main", nil)
	if j := p.r.take(); j != nil || !strings.Contains(p.lastTrace("use"), "expired") {
		t.Fatalf("job %+v, trace %q", j, p.lastTrace("use"))
	}
}

func TestNeedsProjectCurrentProjectOtherRef(t *testing.T) {
	p := newProj(t, `
build: {script: [b], artifacts: {paths: [a.txt]}, rules: [{if: '$CI_COMMIT_BRANCH == "dev"'}]}
use:
  script: [x]
  needs: [{project: $CI_PROJECT_PATH, job: build, ref: dev, artifacts: true}]
  rules: [{if: '$CI_COMMIT_BRANCH == "main"'}]
`)
	p.push("acme/app", "dev", nil)
	built := p.run("success")
	p.push("acme/app", "main", nil)
	if use := p.r.take(); use == nil || len(use.Dependencies) != 1 || use.Dependencies[0].ID != built[0].ID {
		t.Fatalf("dependencies: %+v", use)
	}
}

func TestNeedsProjectPermission(t *testing.T) {
	login := fakeLogin{
		"ana":  {Login: "ana", Name: "Ana", Repos: map[string]forge.Access{"acme/app": forge.Read, "acme/other": forge.Read}},
		"zoe":  {Login: "zoe", Name: "Zoe", Repos: map[string]forge.Access{"acme/app": forge.Write}},
		"root": {Login: "root", Name: "Root"},
	}
	f := &fakeForge{config: consumerCI, files: map[string]string{"acme/other:.gitlab-ci.yml": otherCI}}
	srv, ts := newServerWithLogin(t, filepath.Join(t.TempDir(), "ci.db"), f, login, []string{"root"})
	signIn(t, ts.URL, "ana")
	signIn(t, ts.URL, "zoe")
	signIn(t, ts.URL, "root")
	p := &proj{t: t, srv: srv, f: f, r: runner{t, ts.URL, newRunner(t, srv, nil, true)}}
	p.push("acme/other", "main", &forge.Author{Login: "zoe"})
	p.run("success", "success")

	for _, c := range []struct {
		who     *forge.Author
		allowed bool
	}{
		{&forge.Author{Login: "ana", Name: "Ana"}, true},
		{&forge.Author{Login: "root", Name: "Root"}, true},    // an admin who signed in
		{&forge.Author{Login: "zoe", Name: "Zoe"}, false},     // cannot read acme/other
		{&forge.Author{Login: "ghost", Name: "Ghost"}, false}, // never signed in
		{&forge.Author{Name: "ana"}, false},                   // a display name is not a login
		{&forge.Author{Name: "root"}, false},
		{&forge.Author{Login: "mallory", Name: "root"}, false}, // a display name that looks like an admin
		{nil, false},
	} {
		p.push("acme/app", "main", c.who)
		j := p.r.take()
		if (j != nil) != c.allowed {
			t.Errorf("author %+v: job %+v, want started %v", c.who, j, c.allowed)
		}
		if !c.allowed && !strings.Contains(p.lastTrace("use"), "cannot read that project") {
			t.Errorf("author %+v: trace %q", c.who, p.lastTrace("use"))
		}
		if j != nil {
			p.r.finish(j, "success")
		}
	}
}

// What a job may download is decided when it starts: its sign-in session ending later changes nothing.
func TestNeedsProjectDownloadDoesNotAskTheSession(t *testing.T) {
	var allow atomic.Bool
	allow.Store(true)
	var calls atomic.Int32
	wrapCanRead = func(func(string, string, string) bool) func(string, string, string) bool {
		return func(string, string, string) bool { calls.Add(1); return allow.Load() }
	}
	t.Cleanup(func() { wrapCanRead = nil })
	login := fakeLogin{"ana": {Login: "ana", Repos: map[string]forge.Access{"acme/app": forge.Read}}}
	f := &fakeForge{config: consumerCI, files: map[string]string{"acme/other:.gitlab-ci.yml": otherCI}}
	srv, ts := newServerWithLogin(t, filepath.Join(t.TempDir(), "ci.db"), f, login, nil)
	p := &proj{t: t, srv: srv, f: f, r: runner{t, ts.URL, newRunner(t, srv, nil, true)}}
	p.push("acme/other", "main", nil)
	p.run("success", "success")
	p.push("acme/app", "main", &forge.Author{Login: "ana"})
	use := p.r.take()
	if use == nil || len(use.Dependencies) != 1 {
		t.Fatalf("job: %+v", use)
	}
	allow.Store(false)
	before := calls.Load()
	d := use.Dependencies[0]
	if resp := p.r.do("GET", "/api/v4/jobs/"+itoa(d.ID)+"/artifacts", d.Token, nil, nil); resp.StatusCode != http.StatusOK || calls.Load() != before {
		t.Fatalf("download: %d, session asked %d times", resp.StatusCode, calls.Load()-before)
	}
}

func TestNeedsProjectTagWithTheBranchName(t *testing.T) {
	p := newProj(t, consumerCI)
	p.f.mu.Lock()
	p.f.event = &forge.Event{Repo: "ACME/Other", Ref: "main", Tag: true, Sha: "abc123"}
	p.f.files["ACME/Other:.gitlab-ci.yml"] = otherCI
	p.f.mu.Unlock()
	p.r.do("POST", "/hooks/fake", "", nil, nil)
	p.n++
	waitReady(t, p.srv, p.n)
	p.run("success", "success")
	p.push("acme/app", "main", nil)
	if j := p.r.take(); j != nil || !strings.Contains(p.lastTrace("use"), "no successful run") {
		t.Fatalf("a tag matched: %+v", j)
	}
}

func TestNeedsProjectUnapprovedFork(t *testing.T) {
	f := &fakeForge{config: "use: {script: [x], rules: [{when: always}], needs: [{project: acme/app, job: build, ref: main, artifacts: true}]}\n", event: forkEvent()}
	srv, ts, st, _ := newKeyedServer(t, f)
	st.SetForkPolicy("fake", "acme", "", store.ForkAlways)
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	if j := r.take(); j != nil {
		t.Fatalf("started: %+v", j)
	}
	srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) {
		if tr := string(ps[0].Job("use").Trace); !strings.Contains(tr, "nobody approved") {
			t.Errorf("trace %q", tr)
		}
	})
}

func TestNeedsProjectParse(t *testing.T) {
	ctx := &pipeline.Context{Vars: map[string]string{"CI_PIPELINE_SOURCE": "push", "CI_COMMIT_BRANCH": "main", "CI_PROJECT_PATH": "acme/app"}}
	const ok = "{project: $CI_PROJECT_PATH, job: build, ref: dev, artifacts: true}"
	jobs, err := pipeline.Parse([]byte("a: {script: [x], needs: ["+ok+"]}\n"), ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n := jobs[0].Needs[0]; n.Project != "acme/app" || n.Job != "build" || n.Ref != "dev" || !n.Artifacts {
		t.Fatalf("need: %+v", n)
	}
	if _, err := pipeline.Parse([]byte("a: {script: [x], needs: ["+strings.Repeat(ok+",", 5)+"]}\n"), ctx); err != nil {
		t.Errorf("five entries: %v", err)
	}
	for name, yml := range map[string]string{
		"six entries":      "a: {script: [x], needs: [" + strings.Repeat(ok+",", 6) + "]}",
		"artifacts false":  "a: {script: [x], needs: [{project: p/q, job: b, ref: main, artifacts: false}]}",
		"no artifacts":     "a: {script: [x], needs: [{project: p/q, job: b, ref: main}]}",
		"no ref":           "a: {script: [x], needs: [{project: p/q, job: b, artifacts: true}]}",
		"no job":           "a: {script: [x], needs: [{project: p/q, ref: main, artifacts: true}]}",
		"empty variable":   "a: {script: [x], needs: [{project: $NOPE, job: b, ref: main, artifacts: true}]}",
		"optional":         "a: {script: [x], needs: [{project: p/q, job: b, ref: main, artifacts: true, optional: true}]}",
		"with pipeline":    "a: {script: [x], needs: [{project: p/q, pipeline: 5, job: b, ref: main, artifacts: true}]}",
		"in a trigger job": "a: {trigger: {include: [{local: c.yml}]}, needs: [{project: p/q, job: b, ref: main, artifacts: true}]}",
	} {
		if _, err := pipeline.Parse([]byte(yml), ctx); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

const triggerCI = "go: {trigger: {project: acme/other}, rules: [{when: always}]}\n"

// triggerOutcome pushes acme/app as author and waits for its new trigger job to end, returning its state and trace.
// Unlike push it does not wait for a pipeline count, since the trigger may add a downstream pipeline.
func triggerOutcome(t *testing.T, p *proj, author *forge.Author) (state, trace string) {
	t.Helper()
	seen := map[int64]bool{}
	p.srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) {
		for _, q := range ps {
			seen[q.ID] = true
		}
	})
	p.f.mu.Lock()
	p.f.event = &forge.Event{Repo: "acme/app", Ref: "main", Sha: "abc123", Author: author}
	p.f.mu.Unlock()
	p.r.do("POST", "/hooks/fake", "", nil, nil)
	for range 300 {
		p.srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) {
			for _, q := range ps {
				if j := q.Job("go"); j != nil && !seen[q.ID] {
					state, trace = j.State, string(j.Trace)
				}
			}
		})
		if state == "failed" || state == "success" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return state, trace
}

func TestTriggerProjectNeedsReadAccess(t *testing.T) {
	login := fakeLogin{
		"ana": {Login: "ana", Repos: map[string]forge.Access{"acme/app": forge.Read, "acme/other": forge.Read}},
		"zoe": {Login: "zoe", Repos: map[string]forge.Access{"acme/app": forge.Write}},
	}
	f := &fakeForge{config: triggerCI, files: map[string]string{"acme/other:.gitlab-ci.yml": otherCI}}
	srv, ts := newServerWithLogin(t, filepath.Join(t.TempDir(), "ci.db"), f, login, nil)
	signIn(t, ts.URL, "ana")
	signIn(t, ts.URL, "zoe")
	p := &proj{t: t, srv: srv, f: f, r: runner{t, ts.URL, newRunner(t, srv, nil, true)}}
	setConfig := func(c string) { f.mu.Lock(); f.config = c; f.mu.Unlock() }

	st, denied := triggerOutcome(t, p, &forge.Author{Login: "zoe"})
	if st != "failed" || !strings.Contains(denied, "cannot read that project") {
		t.Errorf("author without access: %s %q", st, denied)
	}
	setConfig("go: {trigger: {project: acme/ghost}, rules: [{when: always}]}\n")
	if st, tr := triggerOutcome(t, p, &forge.Author{Login: "zoe"}); st != "failed" || tr != denied {
		t.Errorf("missing project: %s %q, want the error of a forbidden one: %q", st, tr, denied)
	}
	setConfig(triggerCI)
	if st, tr := triggerOutcome(t, p, &forge.Author{Login: "ana"}); st != "success" {
		t.Errorf("author with access: %s %q", st, tr)
	}
}

func TestTriggerProjectLocalMode(t *testing.T) {
	p := newProj(t, triggerCI)
	if st, tr := triggerOutcome(t, p, nil); st != "success" {
		t.Errorf("local mode: %s %q", st, tr)
	}
}

// Runs somebody can steer (manual runs with variables, trigger:project) never count as the latest success.
func TestNeedsProjectOnlyPushRuns(t *testing.T) {
	p := newProj(t, `
kid: {trigger: {project: acme/other, branch: main}, rules: [{if: '$CI_COMMIT_BRANCH == "trig"'}]}
use:
  script: [x]
  needs: [{project: acme/other, job: build, ref: main, artifacts: true}]
  rules: [{if: '$CI_COMMIT_BRANCH == "main"'}]
`)
	p.push("acme/other", "main", nil)
	pushed := p.run("success", "success")
	_, err := p.srv.RunPipeline("fake", "acme/other", "main", false, map[string]string{"X": "y"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.n++
	waitReady(t, p.srv, p.n)
	p.run("success", "success")
	p.f.mu.Lock()
	p.f.event = &forge.Event{Repo: "acme/app", Ref: "trig", Sha: "abc123"}
	p.f.mu.Unlock()
	p.r.do("POST", "/hooks/fake", "", nil, nil)
	p.n += 2 // the push, and the pipeline its trigger job starts
	waitReady(t, p.srv, p.n)
	p.run("success", "success")
	p.push("acme/app", "main", nil)
	use := p.r.take()
	if use == nil || len(use.Dependencies) != 1 || use.Dependencies[0].ID != pushed[0].ID {
		t.Fatalf("dependencies: %+v, want the push run's job %d", use, pushed[0].ID)
	}
}

func TestNeedsRemoteCap(t *testing.T) {
	ctx := &pipeline.Context{Vars: map[string]string{"CI_PIPELINE_SOURCE": "push", "CI_COMMIT_BRANCH": "main", "CI_PIPELINE_ID": "1"}}
	need := func(n int) string {
		var b strings.Builder
		for i := range n {
			b.WriteString("{pipeline: " + itoa(int64(i+2)) + ", job: b},")
		}
		return "a: {script: [x], needs: [" + b.String() + "]}"
	}
	if _, err := pipeline.Parse([]byte(need(50)), ctx); err != nil {
		t.Errorf("50 entries: %v", err)
	}
	if _, err := pipeline.Parse([]byte(need(51)), ctx); err == nil {
		t.Error("51 entries accepted")
	}
}

// A job started by hand runs with the access of whoever started it, not of the pipeline's author.
func TestNeedsProjectPlayAndRetryUseTheActor(t *testing.T) {
	login := fakeLogin{
		"ana": {Login: "ana", Repos: map[string]forge.Access{"acme/app": forge.Write, "acme/other": forge.Read}},
		"zoe": {Login: "zoe", Repos: map[string]forge.Access{"acme/app": forge.Write}},
	}
	ci := "use: {script: [x], when: manual, needs: [{project: acme/other, job: build, ref: main, artifacts: true}]}\n"
	f := &fakeForge{config: ci, files: map[string]string{"acme/other:.gitlab-ci.yml": otherCI}}
	srv, ts := newServerWithLogin(t, filepath.Join(t.TempDir(), "ci.db"), f, login, nil)
	signIn(t, ts.URL, "ana")
	signIn(t, ts.URL, "zoe")
	p := &proj{t: t, srv: srv, f: f, r: runner{t, ts.URL, newRunner(t, srv, nil, true)}}
	p.push("acme/other", "main", &forge.Author{Login: "ana"})
	p.run("success", "success")
	ana, zoe := &forge.Author{Login: "ana"}, &forge.Author{Login: "zoe"}

	jobID := func() (id int64) {
		srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) {
			j := ps[len(ps)-1].Jobs
			id = j[len(j)-1].ID
		})
		return
	}
	waitFailed := func(job string) {
		t.Helper()
		for range 300 {
			if p.state(job) == "failed" {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("job %s: %s", job, p.state(job))
	}
	// The pipeline author (ana) can read acme/other; zoe, who plays the job, cannot.
	p.push("acme/app", "main", ana)
	if err := srv.Play(jobID(), zoe); err != nil {
		t.Fatal(err)
	}
	if j := p.r.take(); j != nil {
		t.Fatalf("play by a user without access started: %+v", j)
	}
	waitFailed("use")
	if tr := p.lastTrace("use"); !strings.Contains(tr, "cannot read that project") {
		t.Errorf("trace %q", tr)
	}
	// Retried by someone with access, the job runs; by someone without, it does not; nobody signed in keeps the author.
	if err := srv.Retry(jobID(), ana); err != nil {
		t.Fatal(err)
	}
	j := p.r.take()
	if j == nil {
		t.Fatal("retry by a user with access did not start")
	}
	p.r.finish(j, "failed")
	if err := srv.Retry(jobID(), zoe); err != nil {
		t.Fatal(err)
	}
	if j := p.r.take(); j != nil {
		t.Fatalf("retry by a user without access started: %+v", j)
	}
	waitFailed("use")
	if err := srv.Retry(jobID(), nil); err != nil {
		t.Fatal(err)
	}
	if j := p.r.take(); j == nil {
		t.Error("retry without an actor should keep the author's access")
	}
}

func actorLogins() fakeLogin {
	return fakeLogin{
		"ana": {Login: "ana", Repos: map[string]forge.Access{"acme/app": forge.Write, "acme/other": forge.Read}},
		"zoe": {Login: "zoe", Repos: map[string]forge.Access{"acme/app": forge.Write}},
	}
}

func lastJob(srv *coordinator.Server, name string) (j *pipeline.Job) {
	srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) {
		for _, q := range ps {
			for _, x := range q.Jobs {
				if x.Name == name && !x.Retried {
					j = x
				}
			}
		}
	})
	return
}

// A manual trigger:project runs with the access of whoever played it.
func TestTriggerProjectPlayedByActor(t *testing.T) {
	f := &fakeForge{config: "go: {trigger: {project: acme/other}, when: manual}\n", files: map[string]string{"acme/other:.gitlab-ci.yml": otherCI}}
	srv, ts := newServerWithLogin(t, filepath.Join(t.TempDir(), "ci.db"), f, actorLogins(), nil)
	signIn(t, ts.URL, "ana")
	signIn(t, ts.URL, "zoe")
	p := &proj{t: t, srv: srv, f: f, r: runner{t, ts.URL, newRunner(t, srv, nil, true)}}
	p.push("acme/app", "main", &forge.Author{Login: "ana"})
	id := lastJob(srv, "go").ID
	if err := srv.Play(id, &forge.Author{Login: "zoe"}); err != nil {
		t.Fatal(err)
	}
	var state, trace string
	for range 300 {
		j := lastJob(srv, "go")
		srv.Read(func([]*pipeline.Pipeline, map[int64]*pipeline.Job) { state, trace = j.State, string(j.Trace) })
		if state == "failed" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if state != "failed" || !strings.Contains(trace, "cannot read that project") {
		t.Fatalf("trigger played by a user without access: %s %q", state, trace)
	}
	p.f.mu.Lock()
	p.f.config = "go2: {trigger: {project: acme/other}, when: manual}\n"
	p.f.mu.Unlock()
	p.push("acme/app", "main", &forge.Author{Login: "zoe"}) // zoe's pipeline, played by ana, who can read it
	if err := srv.Play(lastJob(srv, "go2").ID, &forge.Author{Login: "ana"}); err != nil {
		t.Fatal(err)
	}
	for range 300 {
		j := lastJob(srv, "go2")
		srv.Read(func([]*pipeline.Pipeline, map[int64]*pipeline.Job) { state = j.State })
		if state == "success" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if state != "success" {
		t.Fatalf("trigger played by a user with access: %s", state)
	}
	// The child keeps the parent's author for attribution, and its jobs carry the actor for access.
	srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) {
		child := ps[len(ps)-1]
		if child.Event.Repo != "acme/other" || child.Event.Author == nil || child.Event.Author.Login != "zoe" {
			t.Errorf("child pipeline: %s author %+v", child.Event.Repo, child.Event.Author)
		}
		for _, cj := range child.Jobs {
			if cj.Actor == nil || cj.Actor.Login != "ana" {
				t.Errorf("child job %s actor %+v", cj.Name, cj.Actor)
			}
		}
	})
	// A played trigger reports running and then its result, never pending after running.
	f.mu.Lock()
	got := strings.Join(f.statuses, " ")
	f.mu.Unlock()
	if i := strings.Index(got, "go2=running"); i < 0 || strings.Contains(got[i:], "go2=pending") {
		t.Errorf("pending after running: %s", got)
	}
}

// The actor survives a restart and automatic retries, and a forge mismatch is named in the trace.
func TestActorPersistsAndMismatchIsNamed(t *testing.T) {
	ci := "use: {script: [x], when: manual, retry: {max: 2, when: script_failure}, needs: [{project: acme/other, job: build, ref: main, artifacts: true}]}\n"
	db := filepath.Join(t.TempDir(), "ci.db")
	f := &fakeForge{config: ci, files: map[string]string{"acme/other:.gitlab-ci.yml": otherCI}}
	srv, ts := newServerWithLogin(t, db, f, actorLogins(), nil)
	signIn(t, ts.URL, "ana")
	p := &proj{t: t, srv: srv, f: f, r: runner{t, ts.URL, newRunner(t, srv, nil, true)}}
	p.push("acme/other", "main", &forge.Author{Login: "ana"})
	p.run("success", "success")
	p.push("acme/app", "main", &forge.Author{Login: "ana"})
	id := lastJob(srv, "use").ID

	// Played by someone signed in through another forge (no login here): denied, with that reason.
	if err := srv.Play(id, &forge.Author{Name: "Zoe"}); err != nil {
		t.Fatal(err)
	}
	if j := p.r.take(); j != nil {
		t.Fatalf("started: %+v", j)
	}
	if tr := p.lastTrace("use"); !strings.Contains(tr, "different forge") {
		t.Errorf("trace %q", tr)
	}

	// Retried by ana, the job is still pending across a restart and keeps her as the actor.
	if err := srv.Retry(id, &forge.Author{Login: "ana"}); err != nil {
		t.Fatal(err)
	}
	if a := lastJob(srv, "use").Actor; a == nil || a.Login != "ana" {
		t.Fatalf("actor before restart: %+v", a)
	}
	srv.Close()
	srv, ts = newServerWithLogin(t, db, f, actorLogins(), nil)
	if a := lastJob(srv, "use").Actor; a == nil || a.Login != "ana" {
		t.Fatalf("actor after restart: %+v", a)
	}
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	j := r.take()
	if j == nil {
		t.Fatal("the retried job did not start")
	}
	// An automatic retry keeps the actor.
	r.do("PUT", "/api/v4/jobs/"+itoa(j.ID), j.Token, []byte(`{"state":"failed","failure_reason":"script_failure","exit_code":1}`), nil)
	if a := lastJob(srv, "use").Actor; a == nil || a.Login != "ana" || lastJob(srv, "use").Attempt < 3 {
		t.Errorf("automatic retry: actor %+v attempt %d", a, lastJob(srv, "use").Attempt)
	}
}
