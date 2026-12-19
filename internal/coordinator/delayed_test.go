package coordinator_test

import (
	"path/filepath"
	"testing"
	"time"

	"gciwog/internal/coordinator"
	"gciwog/internal/pipeline"
)

const delayedConfig = `
stages: [a, b, c]
first: {stage: a, script: [x]}
wait: {stage: b, script: [x], when: delayed, start_in: 1 second}
last: {stage: c, script: [x]}
`

type snapshot struct {
	states   map[string]string
	pipeline string
	runAt    time.Time
}

func look(srv *coordinator.Server) snapshot {
	s := snapshot{states: map[string]string{}}
	srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) {
		s.pipeline = ps[0].Status()
		for _, j := range ps[0].Current() {
			s.states[j.Name] = j.State
			if j.Name == "wait" {
				s.runAt = j.RunAt
			}
		}
	})
	return s
}

func waitState(t *testing.T, srv *coordinator.Server, job, state string) {
	t.Helper()
	for range 300 {
		if look(srv).states[job] == state {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s never became %s: %+v", job, state, look(srv))
}

// schedule runs the first stage of a delayed pipeline so that "wait" is scheduled.
func schedule(t *testing.T, db string) (*coordinator.Server, runner) {
	t.Helper()
	srv, ts := newServer(t, db, &fakeForge{config: delayedConfig})
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	r.run("success", "ok\n")
	if s := look(srv); s.states["wait"] != "scheduled" || s.states["last"] != "pending" || s.pipeline != "running" || s.runAt.IsZero() {
		t.Fatalf("after the first stage: %+v", s)
	}
	if j := r.take(); j != nil {
		t.Fatalf("a scheduled job or a later stage was handed out: %+v", j)
	}
	return srv, r
}

// Use case: a delayed job holds the later stages, starts by itself when its time comes, and then they run.
func TestDelayedJobStartsOnTime(t *testing.T) {
	srv, r := schedule(t, filepath.Join(t.TempDir(), "ci.db"))
	waitState(t, srv, "wait", "pending")
	if got := r.run("success", "ok\n"); got != "wait" {
		t.Fatalf("took %q", got)
	}
	if got := r.run("success", "ok\n"); got != "last" {
		t.Fatalf("took %q", got)
	}
	if s := look(srv); s.pipeline != "success" {
		t.Fatalf("pipeline %+v", s)
	}
}

// Use case: someone starts a delayed job before its time; the timer firing later changes nothing.
func TestDelayedJobPlayedEarly(t *testing.T) {
	srv, r := schedule(t, filepath.Join(t.TempDir(), "ci.db"))
	if err := srv.Play(2, nil); err != nil {
		t.Fatal(err)
	}
	if s := look(srv); s.states["wait"] != "pending" || !s.runAt.IsZero() {
		t.Fatalf("after play: %+v", s)
	}
	if err := srv.Play(2, nil); err == nil {
		t.Fatal("a job that is no longer scheduled cannot be played")
	}
	if got := r.run("success", "ok\n"); got != "wait" {
		t.Fatalf("took %q", got)
	}
	time.Sleep(1200 * time.Millisecond) // the timer fires with nothing scheduled
	if s := look(srv); s.states["wait"] != "success" || s.states["last"] != "pending" {
		t.Fatalf("after the timer: %+v", s)
	}
}

// Use case: a scheduled job is canceled, or its pipeline is; the timer must not bring it back.
func TestDelayedJobCanceled(t *testing.T) {
	db := filepath.Join(t.TempDir(), "ci.db")
	srv, r := schedule(t, db)
	if err := srv.Cancel(2); err != nil {
		t.Fatal(err)
	}
	if s := look(srv); s.states["wait"] != "canceled" || s.states["last"] != "skipped" {
		t.Fatalf("after cancel: %+v", s)
	}
	time.Sleep(1200 * time.Millisecond)
	if s := look(srv); s.states["wait"] != "canceled" || r.take() != nil {
		t.Fatalf("after the timer: %+v", s)
	}

	srv, _ = schedule(t, filepath.Join(t.TempDir(), "ci.db"))
	if err := srv.CancelPipeline(1); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	if s := look(srv); s.states["wait"] != "canceled" || s.pipeline != "canceled" {
		t.Fatalf("after pipeline cancel: %+v", s)
	}
}

// Use case: the server restarts while jobs are scheduled; one whose time passed meanwhile starts at once,
// the other keeps waiting for its time.
func TestDelayedJobSurvivesRestart(t *testing.T) {
	const config = `
stages: [a, b]
first: {stage: a, script: [x]}
past: {stage: b, script: [x], when: delayed, start_in: 1 hour}
future: {stage: b, script: [x], when: delayed, start_in: 1 hour}
`
	db := filepath.Join(t.TempDir(), "ci.db")
	srv, ts := newServer(t, db, &fakeForge{config: config})
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	r.run("success", "ok\n")
	srv.SetRunAt(2, time.Now().Add(-time.Minute))
	srv.SetRunAt(3, time.Now().Add(1500*time.Millisecond))
	srv.Close() // the first server never fires them

	srv, _ = newServer(t, db, &fakeForge{config: config})
	waitState(t, srv, "past", "pending")
	if s := look(srv); s.states["future"] != "scheduled" {
		t.Fatalf("the future job started early: %+v", s)
	}
	waitState(t, srv, "future", "pending")
}
