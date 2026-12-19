package api_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"

	"gciwog/internal/api"
	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
)

// runForge serves one .gitlab-ci.yml for every repo and ref, and fails on ref "missing".
type runForge struct{ config string }

func (f runForge) ParseWebhook(*http.Request) (*forge.Event, error) { return nil, nil }
func (f runForge) ReadFile(forge.Event, string) ([]byte, error)     { return []byte(f.config), nil }
func (f runForge) ChangedFiles(forge.Event, string) ([]string, error) {
	return nil, nil
}
func (f runForge) Resolve(ev forge.Event) (forge.Event, error) {
	if ev.Ref == "missing" {
		return ev, errors.New("no such ref")
	}
	if ev.Ref == "" {
		ev.Ref = "main"
	}
	ev.Sha, ev.DefaultBranch = "abc123", "main"
	return ev, nil
}
func (f runForge) OpenMergeRequests(forge.Event) ([]int, error) { return nil, nil }
func (f runForge) ListFiles(forge.Event) ([]string, error)      { return nil, nil }
func (f runForge) CloneURL(forge.Event) (string, error)         { return "https://example.com/r.git", nil }
func (f runForge) SetStatus(forge.Event, forge.Status) error    { return nil }

// Use case: a developer runs a pipeline from the UI in a repository they can push to.
func TestRunPipelineAPI(t *testing.T) {
	config := "variables:\n  ENV: {value: staging, options: [staging, production], description: Where}\njob: {script: [x]}\n"
	e := newEnvForges(t, fakeLogin{"dev": {Login: "ana", Name: "Ana", Repos: map[string]forge.Access{
		"acme/app": forge.Write, "acme/docs": forge.Read,
	}}}, nil, nil, map[string]forge.Forge{"fake": runForge{config}, "test": runForge{config}})
	e.st.RegisterRepo("test", "acme", "app", "")
	e.st.RegisterRepo("fake", "acme", "app", "")
	e.st.RegisterRepo("fake", "acme", "docs", "")
	e.st.RegisterRepo("fake", "other", "secret", "")

	if resp := e.do(nil, "GET", "/api/v1/run/repos", "", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("without a session: %d", resp.StatusCode)
	}
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	to, _ := url.Parse(e.do(c, "GET", "/auth/start?provider=test", "", nil).Header.Get("Location"))
	e.do(c, "GET", "/auth/callback?code=dev&state="+to.Query().Get("state"), "", nil)

	var repos []api.RunRepo
	e.do(c, "GET", "/api/v1/run/repos", "", &repos)
	if len(repos) != 2 || repos[0] != (api.RunRepo{Forge: "fake", Repo: "acme/app"}) || repos[1] != (api.RunRepo{Forge: "test", Repo: "acme/app"}) {
		t.Errorf("only writable repos: %+v", repos)
	}

	var vars []api.RunVariable
	if resp := e.do(c, "GET", "/api/v1/run/variables?forge=fake&repo=acme/app", "", &vars); resp.StatusCode != http.StatusOK {
		t.Fatalf("variables: %d", resp.StatusCode)
	}
	if len(vars) != 1 || vars[0].Key != "ENV" || vars[0].Value != "staging" || len(vars[0].Options) != 2 || vars[0].Description != "Where" {
		t.Errorf("variables: %+v", vars)
	}
	for path, want := range map[string]int{
		"/api/v1/run/variables?forge=fake&repo=acme/docs":            http.StatusForbidden, // read only
		"/api/v1/run/variables?forge=fake":                           http.StatusBadRequest,
		"/api/v1/run/variables?forge=fake&repo=acme/app&ref=missing": http.StatusBadRequest,
		"/api/v1/run/variables?forge=nope&repo=acme/app":             http.StatusBadRequest,
	} {
		if resp := e.do(c, "GET", path, "", nil); resp.StatusCode != want {
			t.Errorf("GET %s: %d, want %d", path, resp.StatusCode, want)
		}
	}

	for body, want := range map[string]int{
		`{"forge":"fake","repo":"acme/docs"}`:    http.StatusForbidden,
		`{"forge":"fake","repo":"other/secret"}`: http.StatusForbidden,
		`{"forge":"fake"}`:                       http.StatusBadRequest,
		`{"forge":"fake","repo":"acme/app","variables":[{"key":"CI_JOB_TOKEN","value":"x"}]}`:              http.StatusBadRequest,
		`{"forge":"fake","repo":"acme/app","variables":[{"key":"bad key","value":"x"}]}`:                   http.StatusBadRequest,
		`{"forge":"fake","repo":"acme/app","variables":[{"key":"A","value":"1"},{"key":"A","value":"2"}]}`: http.StatusBadRequest,
		`{"forge":"fake","repo":"acme/app","variables":[{"key":"ENV","value":"qa"}]}`:                      http.StatusBadRequest,
		`{"forge":"fake","repo":"acme/app","ref":"missing"}`:                                               http.StatusBadRequest,
	} {
		if resp := e.do(c, "POST", "/api/v1/pipelines", body, nil); resp.StatusCode != want {
			t.Errorf("POST %s: %d, want %d", body, resp.StatusCode, want)
		}
	}

	var ref api.PipelineRef
	if resp := e.do(c, "POST", "/api/v1/pipelines", `{"forge":"fake","repo":"acme/app","variables":[{"key":"ENV","value":"production"}]}`, &ref); resp.StatusCode != http.StatusCreated || ref.ID == 0 {
		t.Fatalf("run: %d %+v", resp.StatusCode, ref)
	}
	var p api.PipelineDetail
	e.do(c, "GET", fmt.Sprintf("/api/v1/pipelines/%d", ref.ID), "", &p)
	if p.Source != "web" || p.Ref != "main" || p.Author == nil || p.Author.Name != "Ana" || !strings.Contains(p.Repo, "acme/app") {
		t.Errorf("pipeline: source=%q ref=%q author=%+v repo=%q", p.Source, p.Ref, p.Author, p.Repo)
	}

	// Signed in through "test", the author's login counts for a run on that forge, and for no other.
	for forgeName, want := range map[string]string{"test": "ana", "fake": ""} {
		var ref api.PipelineRef
		body := `{"forge":"` + forgeName + `","repo":"acme/app"}`
		if resp := e.do(c, "POST", "/api/v1/pipelines", body, &ref); resp.StatusCode != http.StatusCreated {
			t.Fatalf("run on %s: %d", forgeName, resp.StatusCode)
		}
		e.srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) {
			for _, q := range ps {
				if q.ID == ref.ID && q.Event.Author.Login != want {
					t.Errorf("run on %s: author login %q, want %q", forgeName, q.Event.Author.Login, want)
				}
			}
		})
	}
}
