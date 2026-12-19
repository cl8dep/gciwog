package api_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"gciwog/internal/api"
	"gciwog/internal/forge"
)

// Use case: a script outside the forge starts a pipeline with curl and a trigger token, with no sign in.
func TestTriggerPipeline(t *testing.T) {
	config := "variables:\n  ENV: {value: staging, options: [staging, production], description: Where}\njob: {script: [x]}\nweb_only: {script: [x], only: [web]}\ntrig: {script: [x], only: [triggers]}\n"
	e := newEnvForges(t, nil, nil, nil, map[string]forge.Forge{"fake": runForge{config}})
	e.st.RegisterRepo("fake", "acme", "app", "")
	e.st.RegisterRepo("fake", "acme", "other", "")

	var tok api.CreatedTrigger
	if resp := e.do(nil, "POST", "/api/v1/triggers?forge=fake&org=acme&repo=app", `{"description":" deploy hook "}`, &tok); resp.StatusCode != http.StatusCreated || !strings.HasPrefix(tok.Token, "glptt-") || tok.Description != "deploy hook" {
		t.Fatalf("create: %d %+v", resp.StatusCode, tok)
	}
	var other api.CreatedTrigger
	e.do(nil, "POST", "/api/v1/triggers?forge=fake&org=acme&repo=other", `{}`, &other)

	post := func(form url.Values) int {
		resp, err := http.PostForm(e.url+"/api/v1/trigger/pipeline", form)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	for name, tc := range map[string]struct {
		form url.Values
		want int
	}{
		"no token":       {url.Values{"ref": {"main"}}, http.StatusUnauthorized},
		"unknown token":  {url.Values{"token": {"glptt-nope"}}, http.StatusUnauthorized},
		"reserved key":   {url.Values{"token": {tok.Token}, "variables[CI_JOB_TOKEN]": {"x"}}, http.StatusBadRequest},
		"outside option": {url.Values{"token": {tok.Token}, "variables[ENV]": {"qa"}}, http.StatusBadRequest},
		"missing ref":    {url.Values{"token": {tok.Token}, "ref": {"missing"}}, http.StatusBadRequest},
	} {
		if got := post(tc.form); got != tc.want {
			t.Errorf("%s: %d, want %d", name, got, tc.want)
		}
	}
	// The token does not travel in the query string, where a request log would keep it.
	resp, err := http.Post(e.url+"/api/v1/trigger/pipeline?token="+tok.Token, "application/x-www-form-urlencoded", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("token in the query: %d", resp.StatusCode)
	}
	if got := post(url.Values{"token": {tok.Token}, "pad": {strings.Repeat("x", 2<<20)}}); got != http.StatusRequestEntityTooLarge {
		t.Errorf("huge body: %d", got)
	}
	// Refused requests do not count as use.
	var before []api.Trigger
	e.do(nil, "GET", "/api/v1/triggers?forge=fake&org=acme&repo=app", "", &before)
	if len(before) != 1 || before[0].LastUsed != nil {
		t.Errorf("refused requests marked the token used: %+v", before)
	}
	if resp := e.do(nil, "POST", "/api/v1/triggers?forge=fake&org=acme&repo=ghost", `{}`, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("token for an unregistered repository: %d", resp.StatusCode)
	}

	if got := post(url.Values{"token": {tok.Token}, "variables[ENV]": {"production"}}); got != http.StatusCreated {
		t.Fatalf("trigger: %d", got)
	}
	var ps []api.Pipeline
	e.do(nil, "GET", "/api/v1/pipelines", "", &ps)
	if len(ps) != 1 || ps[0].Source != "trigger" || ps[0].Repo != "acme/app" {
		t.Fatalf("pipelines: %+v", ps)
	}
	var d api.PipelineDetail
	e.do(nil, "GET", fmt.Sprintf("/api/v1/pipelines/%d", ps[0].ID), "", &d)
	names := map[string]bool{}
	for _, j := range d.Jobs {
		names[j.Name] = true
	}
	if d.Author == nil || d.Author.Name != "trigger: deploy hook" {
		t.Errorf("author: %+v", d.Author)
	}
	if !names["job"] || !names["trig"] || names["web_only"] {
		t.Errorf("jobs for source trigger: %v", names)
	}

	// A token works for its own repository only.
	got := post(url.Values{"token": {other.Token}})
	e.do(nil, "GET", "/api/v1/pipelines", "", &ps)
	if got != http.StatusCreated || ps[0].Repo != "acme/other" {
		t.Errorf("second token: %d %+v", got, ps)
	}

	var list []api.Trigger
	e.do(nil, "GET", "/api/v1/triggers?forge=fake&org=acme&repo=app", "", &list)
	if len(list) != 1 || list[0].LastUsed == nil || list[0].Description != "deploy hook" {
		t.Errorf("list: %+v", list)
	}
	if resp := e.do(nil, "DELETE", fmt.Sprintf("/api/v1/triggers/%d?forge=fake&org=acme&repo=other", tok.ID), "", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("revoke through another repository: %d", resp.StatusCode)
	}
	if resp := e.do(nil, "DELETE", fmt.Sprintf("/api/v1/triggers/%d?forge=fake&org=acme&repo=app", tok.ID), "", nil); resp.StatusCode != http.StatusNoContent {
		t.Errorf("revoke: %d", resp.StatusCode)
	}
	if got := post(url.Values{"token": {tok.Token}}); got != http.StatusUnauthorized {
		t.Errorf("revoked token: %d", got)
	}
}
