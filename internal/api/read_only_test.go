package api_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"

	"gciwog/internal/api"
	"gciwog/internal/auth"
	"gciwog/internal/coordinator"
	"gciwog/internal/forge"
	"gciwog/internal/store"
)

// Use case: a public instance for open source repositories. Anyone reads pipelines, jobs and logs,
// with or without sign in set up, and nobody changes anything or sees the admin's settings.
func TestReadOnly(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "ci.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := coordinator.New(coordinator.Options{PublicURL: "http://ci", ArtifactsDir: t.TempDir(), Store: st})
	if err != nil {
		t.Fatal(err)
	}
	a := auth.New(map[string]forge.Login{"test": fakeLogin{}}, st, []string{"ana"}, "http://ci")
	a.ReadOnly = true
	rt := gin.New()
	a.Routes(rt)
	api.Routes(rt, st, srv, a, nil, "v1.2.3")
	ts := httptest.NewServer(rt)
	t.Cleanup(func() { ts.Close(); st.Close() })
	e := &env{t, srv, st, ts.URL}
	e.add("acme/app", "main", false, twoStages)
	st.RegisterRepo("fake", "acme", "app", "")

	var u api.User
	e.do(nil, "GET", "/api/v1/user", "", &u)
	if !u.ReadOnly || u.Admin || u.Local || u.Version != "v1.2.3" {
		t.Errorf("user: %+v", u)
	}
	var ps []api.Pipeline
	if resp := e.do(nil, "GET", "/api/v1/pipelines", "", &ps); resp.StatusCode != http.StatusOK || len(ps) != 1 {
		t.Fatalf("pipelines without signing in: %d %+v", resp.StatusCode, ps)
	}
	var d api.PipelineDetail
	e.do(nil, "GET", "/api/v1/pipelines/1", "", &d)
	if d.CanWrite {
		t.Error("guest can write")
	}
	for _, path := range []string{"/api/v1/jobs", "/api/v1/jobs/1", "/api/v1/jobs/1/trace"} {
		if resp := e.do(nil, "GET", path, "", nil); resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s: %d", path, resp.StatusCode)
		}
	}
	for _, path := range []string{"/api/v1/runners", "/api/v1/deliveries", "/api/v1/server-logs", "/api/v1/forges",
		"/api/v1/repos", "/api/v1/vars?forge=fake", "/api/v1/secrets?forge=fake", "/api/v1/environments?forge=fake&org=acme&repo=app"} {
		if resp := e.do(nil, "GET", path, "", nil); resp.StatusCode != http.StatusForbidden {
			t.Errorf("GET %s: %d, want 403", path, resp.StatusCode)
		}
	}
	for _, req := range [][2]string{{"POST", "/api/v1/pipelines/1/cancel"}, {"POST", "/api/v1/jobs/1/retry"},
		{"POST", "/api/v1/runners"}, {"POST", "/api/v1/vars?forge=fake"}, {"DELETE", "/api/v1/secrets/1"}, {"PUT", "/api/v1/vars/1"}} {
		if resp := e.do(nil, req[0], req[1], `{}`, nil); resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s: %d, want 403", req[0], req[1], resp.StatusCode)
		}
	}
	e.do(nil, "GET", "/api/v1/pipelines/1", "", &d)
	if d.Status == "canceled" {
		t.Error("the cancel went through")
	}
	resp, err := http.PostForm(e.url+"/api/v1/trigger/pipeline", url.Values{"token": {"glptt-x"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("trigger on a read-only instance: %d", resp.StatusCode)
	}
}
