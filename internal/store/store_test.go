package store_test

import (
	"path/filepath"
	"testing"
	"time"

	"gciwog/internal/auth"
	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
	"gciwog/internal/store"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestOpen(t *testing.T) { openStore(t) }

func TestOpenInvalidPath(t *testing.T) {
	_, err := store.Open("/nonexistent/path/that/cannot/be/created/db")
	if err == nil {
		t.Error("expected error for uncreateable path")
	}
}

func testPipeline() *pipeline.Pipeline {
	return &pipeline.Pipeline{
		ID:        1,
		ForgeName: "github",
		Event: forge.Event{
			Repo: "acme/app", Ref: "main", Sha: "abc123",
			DefaultBranch: "main", Title: "Fix it",
			CommitAuthor: "Ana",
		},
		Source:  "push",
		Created: time.Now().Truncate(time.Millisecond),
	}
}

func TestPipeline_InsertAndLoad(t *testing.T) {
	s := openStore(t)
	p := testPipeline()
	if err := s.InsertPipeline(p); err != nil {
		t.Fatal(err)
	}
	got, err := s.Pipeline(p.ID)
	if err != nil || got == nil {
		t.Fatalf("Pipeline: %v %v", got, err)
	}
	if got.Event.Repo != "acme/app" || got.Event.Sha != "abc123" {
		t.Errorf("unexpected pipeline: %+v", got.Event)
	}
}

func TestPipeline_NotFound(t *testing.T) {
	s := openStore(t)
	got, err := s.Pipeline(999)
	if err != nil || got != nil {
		t.Errorf("expected nil, got %v %v", got, err)
	}
}

func TestPipelines_Filter(t *testing.T) {
	s := openStore(t)
	p := testPipeline()
	if err := s.InsertPipeline(p); err != nil {
		t.Fatal(err)
	}
	list, total, err := s.Pipelines(store.PipelineFilter{Repos: []string{"acme/app"}, Page: store.Page{Limit: 10}})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(list) != 1 {
		t.Errorf("want 1, got %d/%d", len(list), total)
	}
	// empty repos list returns none
	list, total, err = s.Pipelines(store.PipelineFilter{Repos: []string{}})
	if err != nil || total != 0 || len(list) != 0 {
		t.Errorf("empty repos: want 0, got %d/%d %v", len(list), total, err)
	}
}

func TestRunner_CRUD(t *testing.T) {
	s := openStore(t)
	r := &store.Runner{
		ID: 1, Name: "test-runner", TokenHash: "hash1",
		Tags: []string{"docker"}, Created: time.Now().Truncate(time.Millisecond),
	}
	if err := s.InsertRunner(r); err != nil {
		t.Fatal(err)
	}
	runners, err := s.Runners()
	if err != nil || len(runners) != 1 {
		t.Fatalf("Runners: %v %v", runners, err)
	}

	r.Version = "16.0"
	r.Contacted = time.Now().Truncate(time.Millisecond)
	if err := s.UpdateRunnerContact(r); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteRunner(r.ID); err != nil {
		t.Fatal(err)
	}
	runners, _ = s.Runners()
	if len(runners) != 0 {
		t.Error("runner should be deleted")
	}
}

func TestTrace(t *testing.T) {
	s := openStore(t)
	p := testPipeline()
	j := &pipeline.Job{ID: 10, Token: "tok", Name: "build", Stage: "build", When: "on_success", Attempt: 1, Pipeline: p}
	p.Jobs = []*pipeline.Job{j}
	if err := s.InsertPipeline(p); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendTrace(10, 0, []byte("hello ")); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendTrace(10, 6, []byte("world")); err != nil {
		t.Fatal(err)
	}
	data, start, size, err := s.Trace(10, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "hello world" || start != 0 || size != 11 {
		t.Errorf("trace: %q start=%d size=%d", data, start, size)
	}
}

func TestReport(t *testing.T) {
	s := openStore(t)
	p := testPipeline()
	j := &pipeline.Job{ID: 20, Token: "tok2", Name: "test", Stage: "test", When: "on_success", Attempt: 1, Pipeline: p}
	p.Jobs = []*pipeline.Job{j}
	if err := s.InsertPipeline(p); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertReport(20, "junit", map[string]any{"ok": true}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Report(20, "junit")
	if err != nil || got == nil {
		t.Fatalf("Report: %v %v", got, err)
	}
	got2, _ := s.Report(20, "terraform")
	if got2 != nil {
		t.Error("missing report should return nil")
	}
	reports, err := s.PipelineReports(1, "junit")
	if err != nil || len(reports) != 1 {
		t.Errorf("PipelineReports: %v %v", reports, err)
	}
}

func TestSession(t *testing.T) {
	s := openStore(t)
	ss := auth.Session{
		ID:      "sess1",
		Login:   "ana",
		Name:    "Ana Garcia",
		Repos:   map[string]forge.Access{"acme/app": forge.Write},
		Expires: time.Now().Add(time.Hour).Truncate(time.Millisecond),
	}
	if err := s.CreateSession(ss); err != nil {
		t.Fatal(err)
	}
	got, err := s.Session("sess1")
	if err != nil || got == nil {
		t.Fatalf("Session: %v %v", got, err)
	}
	if got.Login != "ana" || got.Repos["acme/app"] != forge.Write {
		t.Errorf("unexpected session: %+v", got)
	}
	// expired session
	expired := auth.Session{ID: "sess2", Login: "x", Expires: time.Now().Add(-time.Minute)}
	s.CreateSession(expired)
	if got2, _ := s.Session("sess2"); got2 != nil {
		t.Error("expired session should return nil")
	}
}
