package api_test

import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"testing"
	"time"

	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
)

// Use case: someone who can only read a repository cannot run a fork's code by approving its pipeline.
func TestApproveNeedsWrite(t *testing.T) {
	e := newEnv(t, fakeLogin{
		"reader": {Login: "ana", Repos: map[string]forge.Access{"acme/app": forge.Read}},
		"writer": {Login: "bob", Repos: map[string]forge.Access{"acme/app": forge.Write}},
	})
	p := &pipeline.Pipeline{Event: forge.Event{Repo: "acme/app", Ref: "patch-1", Sha: "f0f0f0", Fork: "mallory/app",
		MergeRequest: &forge.MergeRequest{IID: 7}}, Created: time.Now(), Source: "merge_request_event", Approval: pipeline.Waiting}
	if err := e.srv.Add(p); err != nil {
		t.Fatal(err)
	}
	signIn := func(code string) *http.Client {
		jar, _ := cookiejar.New(nil)
		c := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		to, _ := url.Parse(e.do(c, "GET", "/auth/start?provider=test", "", nil).Header.Get("Location"))
		e.do(c, "GET", "/auth/callback?code="+code+"&state="+to.Query().Get("state"), "", nil)
		return c
	}
	var d struct {
		Status, Fork, Approval string
	}
	e.do(signIn("reader"), "GET", "/api/v1/pipelines/1", "", &d)
	if d.Status != pipeline.Manual || d.Fork != "mallory/app" || d.Approval != pipeline.Waiting {
		t.Errorf("pipeline: %+v", d)
	}
	if resp := e.do(signIn("reader"), "POST", "/api/v1/pipelines/1/approve", "", nil); resp.StatusCode != http.StatusForbidden {
		t.Errorf("reader approves: %d", resp.StatusCode)
	}
	// The writer gets past the check; this pipeline has no forge to read the fork from, so it cannot run.
	if resp := e.do(signIn("writer"), "POST", "/api/v1/pipelines/1/approve", "", nil); resp.StatusCode != http.StatusConflict {
		t.Errorf("writer approves: %d", resp.StatusCode)
	}
}
