package coordinator_test

import (
	"errors"
	"slices"
	"testing"

	"gciwog/internal/coordinator"
	"gciwog/internal/forge"
	"gciwog/internal/store"
)

// Use case: someone runs a pipeline by hand, picks a value from a variable's options, and the
// jobs get it over the file's and the admin's values, with expand: false and secrets kept literal.
func TestManualRun(t *testing.T) {
	f := &fakeForge{config: `
variables:
  DEPLOY_ENV: {value: staging, options: [staging, production], description: Where to deploy}
  PLAIN: x
  RAW_PASS: {value: "pa$$word$HOME", expand: false}
  SHADOWED: {value: "a$b", expand: false}
workflow:
  rules:
    - if: $CI_PIPELINE_SOURCE == "web"
build:
  variables: {SHADOWED: plain}
  script: [x]
`}
	srv, ts, st, _ := newKeyedServer(t, f)
	st.RegisterRepo("fake", "acme", "app", "inst-1")
	if err := st.CreateScopeVar(&store.ScopeVar{Forge: "fake", Org: "acme", Repo: "app", Key: "DEPLOY_ENV", Value: "admin"}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateScopeSecret(&store.ScopeSecret{Forge: "fake", Key: "TOKEN", Value: "s3$cret"}); err != nil {
		t.Fatal(err)
	}

	form, err := srv.RunForm("fake", "acme/app", "", false)
	if err != nil || len(form) != 1 || form[0].Key != "DEPLOY_ENV" || !slices.Equal(form[0].Options, []string{"staging", "production"}) {
		t.Fatalf("form: %+v %v", form, err)
	}

	for name, run := range map[string]func() error{
		"unknown forge":     func() error { _, err := srv.RunPipeline("nope", "acme/app", "", false, nil, nil); return err },
		"unregistered repo": func() error { _, err := srv.RunPipeline("fake", "acme/other", "", false, nil, nil); return err },
		"missing ref":       func() error { _, err := srv.RunPipeline("fake", "acme/app", "missing", false, nil, nil); return err },
		"value not in options": func() error {
			_, err := srv.RunPipeline("fake", "acme/app", "", false, map[string]string{"DEPLOY_ENV": "qa"}, nil)
			return err
		},
		"form of missing ref": func() error { _, err := srv.RunForm("fake", "acme/app", "missing", false); return err },
	} {
		if err := run(); !errors.Is(err, coordinator.ErrBadRun) {
			t.Errorf("%s: %v, want ErrBadRun", name, err)
		}
	}

	pid, err := srv.RunPipeline("fake", "acme/app", "", false, map[string]string{"DEPLOY_ENV": "production"}, &forge.Author{Name: "Ana"})
	if err != nil || pid == 0 {
		t.Fatalf("run: %d %v", pid, err)
	}
	if !slices.Contains(f.scopes, "inst-1") {
		t.Errorf("the repo's stored scope must reach the forge: %v", f.scopes)
	}
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	waitReady(t, srv, int(pid))
	j := r.take()
	if j == nil {
		t.Fatal("no job")
	}
	type v struct {
		value string
		raw   bool
		n     int
	}
	got := map[string]v{}
	for _, kv := range j.Variables {
		g := got[kv.Key]
		got[kv.Key] = v{kv.Value, kv.Raw, g.n + 1}
	}
	for k, w := range map[string]v{
		"DEPLOY_ENV":         {"production", false, 1}, // the run's value beats the file's and the admin's
		"CI_PIPELINE_SOURCE": {"web", false, 1},
		"CI_COMMIT_BRANCH":   {"main", false, 1},
		"RAW_PASS":           {"pa$$word$HOME", true, 1},
		"SHADOWED":           {"plain", false, 1}, // the job's plain value replaced the raw one
		"PLAIN":              {"x", false, 1},
		"TOKEN":              {"s3$cret", true, 1}, // secrets are literal
	} {
		if got[k] != w {
			t.Errorf("%s = %+v, want %+v", k, got[k], w)
		}
	}

	tagID, err := srv.RunPipeline("fake", "acme/app", "v1.0", true, nil, nil)
	if err != nil {
		t.Fatalf("tag run: %v", err)
	}
	waitReady(t, srv, int(tagID))
	tagged := map[string]string{}
	for _, kv := range r.take().Variables {
		tagged[kv.Key] = kv.Value
	}
	if tagged["CI_COMMIT_TAG"] != "v1.0" || tagged["CI_COMMIT_BRANCH"] != "" {
		t.Errorf("tag run: CI_COMMIT_TAG=%q CI_COMMIT_BRANCH=%q", tagged["CI_COMMIT_TAG"], tagged["CI_COMMIT_BRANCH"])
	}
}

// Use case: workflow:rules that only allow pushes refuse a manual run instead of creating nothing silently.
func TestManualRunFilteredByWorkflow(t *testing.T) {
	f := &fakeForge{config: "workflow: {rules: [{if: $CI_PIPELINE_SOURCE == \"push\"}]}\njob: {script: [x]}\n"}
	srv, _, st, _ := newKeyedServer(t, f)
	st.RegisterRepo("fake", "acme", "app", "")
	if _, err := srv.RunPipeline("fake", "acme/app", "", false, nil, nil); !errors.Is(err, coordinator.ErrBadRun) {
		t.Errorf("filtered run: %v, want ErrBadRun", err)
	}
	f.config = "job: {script: [x]\n" // broken YAML still makes a failed pipeline to look at, as a push does
	if pid, err := srv.RunPipeline("fake", "acme/app", "", false, nil, nil); err != nil || pid == 0 {
		t.Errorf("broken file: %d %v", pid, err)
	}
}
