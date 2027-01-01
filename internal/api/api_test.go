package api_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"gciwog/internal/api"
	"gciwog/internal/auth"
	"gciwog/internal/coordinator"
	"gciwog/internal/coordinator/reports"
	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
	"gciwog/internal/store"
)

type fakeLogin map[string]forge.User

func (fakeLogin) AuthURL(state, redirect string) string {
	return "https://forge.example/authorize?state=" + state
}

func (l fakeLogin) Login(code, _ string) (forge.User, error) {
	if u, ok := l[code]; ok {
		return u, nil
	}
	return forge.User{}, errors.New("bad code")
}

type env struct {
	t   *testing.T
	srv *coordinator.Server
	st  *store.Store
	url string
}

// newEnv starts the API; a nil login means local mode, where the test client is admin.
func newEnv(t *testing.T, login forge.Login) *env {
	t.Helper()
	return newEnvWith(t, login, nil, nil)
}

// newEnvWith is newEnv with a secrets key and configured forges.
func newEnvWith(t *testing.T, login forge.Login, secretKey []byte, forgeURLs map[string]string) *env {
	t.Helper()
	return newEnvForges(t, login, secretKey, forgeURLs, nil)
}

// newEnvForges is newEnvWith with forges the coordinator can call, for manual runs.
func newEnvForges(t *testing.T, login forge.Login, secretKey []byte, forgeURLs map[string]string, forges map[string]forge.Forge) *env {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "ci.db"), secretKey)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := coordinator.New(coordinator.Options{PublicURL: "http://ci", ArtifactsDir: t.TempDir(), Store: st, Forges: forges})
	if err != nil {
		t.Fatal(err)
	}
	var logins map[string]forge.Login
	if login != nil {
		logins = map[string]forge.Login{"test": login}
	}
	a := auth.New(logins, st, nil, "http://ci")
	rt := gin.New()
	a.Routes(rt)
	api.Routes(rt, st, srv, a, forgeURLs, "v1.2.3")
	ts := httptest.NewServer(rt)
	t.Cleanup(func() { ts.Close(); st.Close() })
	return &env{t, srv, st, ts.URL}
}

// add starts a local pipeline from config.
func (e *env) add(repo, ref string, tag bool, config string) *pipeline.Pipeline {
	e.t.Helper()
	return e.addChild(repo, ref, tag, config, 0)
}

// addChild starts a pipeline as the trigger job parent would.
func (e *env) addChild(repo, ref string, tag bool, config string, parent int64) *pipeline.Pipeline {
	e.t.Helper()
	p := &pipeline.Pipeline{Event: forge.Event{Repo: repo, Ref: ref, Tag: tag, Sha: "abcdef0123",
		Author: &forge.Author{ID: "42", Name: "ana", Avatar: "https://avatars.example/ana"}}, Created: time.Now(), Ready: true, Source: "push",
		ParentJob: parent}
	cfg, err := pipeline.ParseConfig([]byte(config), &pipeline.Context{Vars: e.srv.Predefined(p)})
	if err != nil {
		e.t.Fatal(err)
	}
	p.Apply(cfg)
	if err := e.srv.Add(p); err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *env) do(c *http.Client, method, path string, body string, out any) *http.Response {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.url+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if out != nil && resp.StatusCode < 300 {
		if err := json.Unmarshal(data, out); err != nil {
			e.t.Fatalf("%s %s: %v: %s", method, path, err, data)
		}
	}
	return resp
}

const twoStages = "stages: [build, test]\nbuild: {stage: build, script: [x]}\ntest: {stage: test, script: [x]}\n"

func TestPipelinesArePagedFromTheDatabase(t *testing.T) {
	e := newEnv(t, nil)
	for i := 0; i < 25; i++ {
		e.add("acme/app", "main", i%5 == 0, twoStages)
	}
	var page []api.Pipeline
	resp := e.do(nil, "GET", "/api/v1/pipelines?per_page=10&page=2", "", &page)
	if resp.StatusCode != 200 || resp.Header.Get("X-Total") != "25" || len(page) != 10 || page[0].ID != 15 {
		t.Fatalf("page 2: %d total=%s %d items, first %+v", resp.StatusCode, resp.Header.Get("X-Total"), len(page), page)
	}
	if a := page[0].Author; a == nil || *a != (api.Author{ID: "42", Name: "ana", Avatar: "https://avatars.example/ana"}) {
		t.Fatalf("author: %+v", a)
	}
	if len(page[0].Stages) != 2 || page[0].Stages[0].Status != pipeline.Pending || page[0].Stages[0].Jobs != nil {
		t.Fatalf("list stages: %+v", page[0].Stages)
	}
	resp = e.do(nil, "GET", "/api/v1/pipelines?scope=tags", "", &page)
	if resp.Header.Get("X-Total") != "5" || !page[0].Tag {
		t.Fatalf("tags: %s %+v", resp.Header.Get("X-Total"), page)
	}
	if resp := e.do(nil, "GET", "/api/v1/pipelines?per_page=500", "", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("per_page over the limit: %d", resp.StatusCode)
	}

	var p api.PipelineDetail
	e.do(nil, "GET", "/api/v1/pipelines/3", "", &p)
	if p.ID != 3 || len(p.Jobs) != 2 || p.Stages[1].Jobs[0].Name != "test" || !p.CanWrite {
		t.Fatalf("pipeline: %+v", p)
	}
	if resp := e.do(nil, "GET", "/api/v1/pipelines/99", "", nil); resp.StatusCode != 404 {
		t.Fatalf("missing pipeline: %d", resp.StatusCode)
	}
}

func TestJobsTracesAndActions(t *testing.T) {
	e := newEnv(t, nil)
	p := e.add("acme/app", "main", false, twoStages+"deploy: {stage: build, script: [x], when: manual}\n")
	build := p.Jobs[0]
	log := "line one\n" + strings.Repeat("é", 10) + "\n"
	if err := e.st.AppendTrace(build.ID, 0, []byte(log[:12])); err != nil { // splits "é" across chunks
		t.Fatal(err)
	}
	if err := e.st.AppendTrace(build.ID, 12, []byte(log[12:])); err != nil {
		t.Fatal(err)
	}

	var tr api.Trace
	e.do(nil, "GET", "/api/v1/jobs/1/trace", "", &tr)
	if tr.Content != log || tr.Size != len(log) || tr.Offset != 0 || tr.Complete {
		t.Fatalf("whole log: %+v", tr)
	}
	e.do(nil, "GET", "/api/v1/jobs/1/trace?offset=11", "", &tr)
	if tr.Offset != 11 || tr.Content != log[11:] {
		t.Fatalf("from an offset: %+v", tr)
	}
	e.do(nil, "GET", "/api/v1/jobs/1/trace?offset=-4", "", &tr) // inside an "é": starts at the next character
	if tr.Offset != len(log)-3 || tr.Content != log[len(log)-3:] {
		t.Fatalf("tail: %+v", tr)
	}
	if tr.Next != len(log) {
		t.Fatalf("next after the tail: %+v", tr)
	}
	e.do(nil, "GET", "/api/v1/jobs/1/trace?offset=999", "", &tr)
	if tr.Content != "" || tr.Size != len(log) {
		t.Fatalf("past the end: %+v", tr)
	}

	// Invalid UTF-8 reaches the client as U+FFFD, longer than the byte it replaces: Next, not the
	// content's length, says where to read on.
	test := p.Jobs[1]
	bad := "a\xe9b\n"
	if err := e.st.AppendTrace(test.ID, 0, []byte(bad)); err != nil {
		t.Fatal(err)
	}
	e.do(nil, "GET", fmt.Sprintf("/api/v1/jobs/%d/trace", test.ID), "", &tr)
	if tr.Next != len(bad) || tr.Size != len(bad) || len(tr.Content) == len(bad) {
		t.Fatalf("invalid UTF-8: %+v", tr)
	}

	var jobs []api.JobListItem
	resp := e.do(nil, "GET", "/api/v1/jobs?scope=all", "", &jobs)
	if resp.Header.Get("X-Total") != "3" || jobs[0].Name != "test" || jobs[0].Pipeline.Status != "pending" || jobs[0].Pipeline.ID != p.ID {
		t.Fatalf("jobs: %s %+v", resp.Header.Get("X-Total"), jobs)
	}

	var j api.JobDetail
	e.do(nil, "GET", "/api/v1/jobs/2", "", &j)
	if j.Status != pipeline.Manual || len(j.StageJobs) != 2 || j.Pipeline.ID != p.ID || !j.CanWrite {
		t.Fatalf("job: %+v", j)
	}
	if resp := e.do(nil, "POST", "/api/v1/jobs/2/play", "", nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("play: %d", resp.StatusCode)
	}
	if resp := e.do(nil, "POST", "/api/v1/jobs/2/play", "", nil); resp.StatusCode != http.StatusConflict {
		t.Fatalf("play twice: %d", resp.StatusCode)
	}
	if resp := e.do(nil, "POST", "/api/v1/pipelines/1/cancel", "", nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("cancel: %d", resp.StatusCode)
	}
	var after api.PipelineDetail
	e.do(nil, "GET", "/api/v1/pipelines/1", "", &after)
	if after.Status != pipeline.Canceled {
		t.Fatalf("canceled pipeline reads as %s", after.Status)
	}
	var finished []api.Pipeline
	if resp := e.do(nil, "GET", "/api/v1/pipelines?scope=finished", "", &finished); resp.Header.Get("X-Total") != "1" {
		t.Fatalf("finished: %s", resp.Header.Get("X-Total"))
	}
	// The stored status counts the new attempt, so the list, read from the database, agrees.
	if resp := e.do(nil, "POST", "/api/v1/jobs/1/retry", "", nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("retry: %d", resp.StatusCode)
	}
	if resp := e.do(nil, "GET", "/api/v1/pipelines?scope=finished", "", &finished); resp.Header.Get("X-Total") != "0" {
		t.Fatalf("finished after a retry: %s %+v", resp.Header.Get("X-Total"), finished)
	}
	var all []api.Pipeline
	e.do(nil, "GET", "/api/v1/pipelines", "", &all)
	var stages []string
	for _, st := range all[0].Stages {
		stages = append(stages, st.Name)
	}
	if strings.Join(stages, ",") != "build,test" {
		t.Fatalf("a retry splits its stage: %v", stages)
	}
}

func TestRunners(t *testing.T) {
	e := newEnv(t, nil)
	if resp := e.do(nil, "POST", "/api/v1/runners", `{"name":"box","tags":[" a ","a",""],"run_untagged":false}`, nil); resp.StatusCode != 201 {
		t.Fatalf("create: %d", resp.StatusCode)
	}
	var created struct {
		api.Runner
		Token string
	}
	e.do(nil, "POST", "/api/v1/runners", `{"name":"two","run_untagged":true}`, &created)
	if !strings.HasPrefix(created.Token, "glrt-") || created.ID != 2 || created.Name != "two" {
		t.Fatalf("created: %+v", created)
	}
	if resp := e.do(nil, "POST", "/api/v1/runners", `{"name":"none","run_untagged":false}`, nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("a runner that can never run a job: %d", resp.StatusCode)
	}
	var rs []api.Runner
	e.do(nil, "GET", "/api/v1/runners", "", &rs)
	if len(rs) != 2 || strings.Join(rs[0].Tags, ",") != "a" || rs[0].Online {
		t.Fatalf("runners: %+v", rs)
	}
	if resp := e.do(nil, "DELETE", "/api/v1/runners/1", "", nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: %d", resp.StatusCode)
	}
}

func TestAccess(t *testing.T) {
	e := newEnv(t, fakeLogin{"reader": {Login: "ana", Name: "Ana", Repos: map[string]forge.Access{"acme/app": forge.Read}}})
	e.add("acme/app", "main", false, twoStages)
	e.add("acme/secret", "main", false, twoStages)

	if resp := e.do(nil, "GET", "/api/v1/pipelines", "", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("without a session: %d", resp.StatusCode)
	}
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp := e.do(c, "GET", "/auth/start?provider=test", "", nil)
	to, _ := url.Parse(resp.Header.Get("Location"))
	if resp := e.do(c, "GET", "/auth/callback?code=reader&state="+to.Query().Get("state"), "", nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("sign in: %d", resp.StatusCode)
	}

	var u api.User
	e.do(c, "GET", "/api/v1/user", "", &u)
	if u.Login != "ana" || u.Admin || u.Local {
		t.Fatalf("user: %+v", u)
	}
	var ps []api.Pipeline
	resp = e.do(c, "GET", "/api/v1/pipelines", "", &ps)
	if resp.Header.Get("X-Total") != "1" || ps[0].Repo != "acme/app" {
		t.Fatalf("visible pipelines: %s %+v", resp.Header.Get("X-Total"), ps)
	}
	var jobs []api.JobListItem
	if resp := e.do(c, "GET", "/api/v1/jobs", "", &jobs); resp.Header.Get("X-Total") != "2" {
		t.Fatalf("visible jobs: %s", resp.Header.Get("X-Total"))
	}
	// Triggers across repositories: links to a pipeline the reader cannot see are left out.
	e.add("acme/app", "main", false, "triggers: {trigger: acme/secret, when: manual}\nsame: {trigger: acme/app, when: manual}\n") // 3, jobs 5 and 6
	e.addChild("acme/secret", "main", false, twoStages, 5)                                                                        // 4
	e.addChild("acme/app", "main", false, twoStages, 6)                                                                           // 5
	e.addChild("acme/app", "main", false, twoStages, 3)                                                                           // 6, from acme/secret
	var parent api.PipelineDetail
	e.do(c, "GET", "/api/v1/pipelines/3", "", &parent)
	down := map[int64]*api.PipelineRef{}
	for _, j := range parent.Jobs {
		down[j.ID] = j.Downstream
	}
	if len(down) != 2 || down[5] != nil || down[6] == nil || down[6].ID != 5 {
		t.Fatalf("downstream: %+v", parent.Jobs)
	}
	var j api.JobDetail
	e.do(c, "GET", "/api/v1/jobs/5", "", &j)
	if j.ID != 5 || j.Downstream != nil {
		t.Fatalf("job downstream in an unreadable repository: %+v", j.Downstream)
	}
	var child api.PipelineDetail
	e.do(c, "GET", "/api/v1/pipelines/6", "", &child)
	if child.ID != 6 || child.Upstream != nil {
		t.Fatalf("upstream in an unreadable repository: %+v", child.Upstream)
	}
	e.do(c, "GET", "/api/v1/pipelines/5", "", &child)
	if child.Upstream == nil || child.Upstream.ID != 3 {
		t.Fatalf("readable upstream: %+v", child.Upstream)
	}

	for path, want := range map[string]int{
		"GET /api/v1/pipelines/2":                       404, // another repository: not found, so it does not leak
		"GET /api/v1/jobs/3/trace":                      404,
		"GET /api/v1/jobs/3/artifacts/x":                404,
		"POST /api/v1/pipelines/1/cancel":               403, // read access only
		"POST /api/v1/jobs/1/retry":                     403,
		"GET /api/v1/runners":                           403,
		"GET /api/v1/forges":                            403,
		"GET /api/v1/orgs/all":                          403,
		"GET /api/v1/repos/all":                         403,
		"POST /api/v1/orgs":                             403,
		"GET /api/v1/vars?forge=f":                      403,
		"POST /api/v1/vars?forge=f":                     403,
		"GET /api/v1/secrets?forge=f":                   403,
		"DELETE /api/v1/secrets/1":                      403,
		"GET /api/v1/environments?forge=f&org=o&repo=r": 403,
		"DELETE /api/v1/environments/1":                 403,
		"GET /api/v1/pipelines/1":                       200,
	} {
		method, p, _ := strings.Cut(path, " ")
		if resp := e.do(c, method, p, "", nil); resp.StatusCode != want {
			t.Errorf("%s: %d, want %d", path, resp.StatusCode, want)
		}
	}
	req, _ := http.NewRequest("POST", e.url+"/api/v1/pipelines/1/cancel", nil)
	req.Header.Set("Origin", "https://evil.example")
	if resp, err := c.Do(req); err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site request: %v %v", resp, err)
	}
}

func TestScopedVarEnvMustBeDefined(t *testing.T) {
	e := newEnv(t, nil)
	repo := "/api/v1/vars?forge=f&org=o&repo=r"
	if resp := e.do(nil, "POST", repo, `{"key":"A","env":"staging"}`, nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("undefined env: got %d, want 400", resp.StatusCode)
	}
	if resp := e.do(nil, "POST", "/api/v1/vars?forge=f&org=o", `{"key":"A","env":"staging"}`, nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("env on org scope: got %d, want 400", resp.StatusCode)
	}
	if resp := e.do(nil, "POST", "/api/v1/environments?forge=f&org=o&repo=r", `{"name":"staging"}`, nil); resp.StatusCode != http.StatusCreated {
		t.Fatalf("create env: got %d", resp.StatusCode)
	}
	var v struct{ ID int64 }
	if resp := e.do(nil, "POST", repo, `{"key":"A","env":"staging"}`, &v); resp.StatusCode != http.StatusCreated {
		t.Fatalf("defined env: got %d, want 201", resp.StatusCode)
	}
	if resp := e.do(nil, "PUT", fmt.Sprintf("/api/v1/vars/%d", v.ID), `{"key":"A","env":"Staging"}`, nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("update to undefined env (case differs): got %d, want 400", resp.StatusCode)
	}
	if resp := e.do(nil, "POST", repo, `{"key":"B"}`, nil); resp.StatusCode != http.StatusCreated {
		t.Fatalf("no env: got %d, want 201", resp.StatusCode)
	}
}

func TestScopeVarInputValidation(t *testing.T) {
	e := newEnv(t, nil)
	if resp := e.do(nil, "POST", "/api/v1/vars?forge=f&repo=app", `{"key":"A"}`, nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("repo without org: got %d, want 400", resp.StatusCode)
	}
	if resp := e.do(nil, "GET", "/api/v1/vars?forge=f&repo=app", "", nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("list repo without org: got %d, want 400", resp.StatusCode)
	}
	if resp := e.do(nil, "POST", "/api/v1/vars", `{"key":"A"}`, nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("missing forge: got %d, want 400", resp.StatusCode)
	}
	for _, key := range []string{"", "A B", "1A", "A=B", "A-B", "ÁRBOL", "CI", "CI_JOB_TOKEN", "CI_CUSTOM"} {
		body, _ := json.Marshal(map[string]string{"key": key})
		if resp := e.do(nil, "POST", "/api/v1/vars?forge=f", string(body), nil); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("key %q: got %d, want 400", key, resp.StatusCode)
		}
	}
	for _, key := range []string{"CIRCLE", "MY_CI_VAR", "ci_lower"} {
		body, _ := json.Marshal(map[string]string{"key": key})
		if resp := e.do(nil, "POST", "/api/v1/vars?forge=f", string(body), nil); resp.StatusCode != http.StatusCreated {
			t.Errorf("key %q is not reserved: got %d, want 201", key, resp.StatusCode)
		}
	}
	if resp := e.do(nil, "POST", "/api/v1/vars?forge=f", `{"key":"_OK_1"}`, nil); resp.StatusCode != http.StatusCreated {
		t.Fatalf("valid key: got %d", resp.StatusCode)
	}
	if resp := e.do(nil, "POST", "/api/v1/vars?forge=f", `{"key":"_OK_1"}`, nil); resp.StatusCode != http.StatusConflict {
		t.Errorf("duplicate key: got %d, want 409", resp.StatusCode)
	}
	if resp := e.do(nil, "POST", "/api/v1/vars?forge=f&org=o", `{"key":"_OK_1"}`, nil); resp.StatusCode != http.StatusCreated {
		t.Errorf("same key at another scope: got %d, want 201", resp.StatusCode)
	}
	if resp := e.do(nil, "PUT", "/api/v1/vars/9999", `{"key":"A"}`, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("update missing var: got %d, want 404", resp.StatusCode)
	}
}

func TestSecretsWithoutSecretKey(t *testing.T) {
	e := newEnv(t, nil)
	if resp := e.do(nil, "POST", "/api/v1/secrets?forge=f", `{"key":"S","value":"v"}`, nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("create secret without secret_key: got %d, want 400", resp.StatusCode)
	}
	if resp := e.do(nil, "GET", "/api/v1/secrets?forge=f", "", nil); resp.StatusCode != http.StatusOK {
		t.Errorf("list secrets without secret_key: got %d, want 200", resp.StatusCode)
	}
}

func TestEnvironmentLifecycle(t *testing.T) {
	e := newEnv(t, nil)
	envs := "/api/v1/environments?forge=f&org=o&repo=r"
	if resp := e.do(nil, "POST", "/api/v1/environments?forge=f&org=o", `{"name":"prod"}`, nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("environment without repo: got %d, want 400", resp.StatusCode)
	}
	var env struct{ ID int64 }
	if resp := e.do(nil, "POST", envs, `{"name":"prod","description":"live"}`, &env); resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: got %d", resp.StatusCode)
	}
	if resp := e.do(nil, "POST", envs, `{"name":"prod"}`, nil); resp.StatusCode != http.StatusConflict {
		t.Errorf("duplicate: got %d, want 409", resp.StatusCode)
	}
	var v struct{ ID int64 }
	if resp := e.do(nil, "POST", "/api/v1/vars?forge=f&org=o&repo=r", `{"key":"A","env":"prod"}`, &v); resp.StatusCode != http.StatusCreated {
		t.Fatalf("scoped var: got %d", resp.StatusCode)
	}
	path := fmt.Sprintf("/api/v1/environments/%d", env.ID)
	if resp := e.do(nil, "DELETE", path, "", nil); resp.StatusCode != http.StatusConflict {
		t.Errorf("delete in use: got %d, want 409", resp.StatusCode)
	}
	e.do(nil, "DELETE", fmt.Sprintf("/api/v1/vars/%d", v.ID), "", nil)
	if resp := e.do(nil, "DELETE", path, "", nil); resp.StatusCode != http.StatusNoContent {
		t.Errorf("delete unused: got %d, want 204", resp.StatusCode)
	}
	if resp := e.do(nil, "DELETE", path, "", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("delete twice: got %d, want 404", resp.StatusCode)
	}
}

// The repository column links to the repository on its forge, which needs the forge's URL.
func TestRepoURL(t *testing.T) {
	e := newEnvWith(t, nil, nil, map[string]string{"forgejo": "https://git.example/"})
	e.add("acme/local", "main", false, "build: {script: [x]}\n")
	p := &pipeline.Pipeline{ForgeName: "forgejo", Event: forge.Event{Repo: "acme/app", Ref: "main", Sha: "abc"}, Created: time.Now(), Ready: true, Source: "push"}
	cfg, err := pipeline.ParseConfig([]byte("build: {script: [x]}\n"), &pipeline.Context{Vars: e.srv.Predefined(p)})
	if err != nil {
		t.Fatal(err)
	}
	p.Apply(cfg)
	if err := e.srv.Add(p); err != nil {
		t.Fatal(err)
	}
	var ps []api.Pipeline
	e.do(nil, "GET", "/api/v1/pipelines", "", &ps)
	urls := map[string]string{}
	for _, p := range ps {
		urls[p.Repo] = p.RepoURL
	}
	if urls["acme/app"] != "https://git.example/acme/app" || urls["acme/local"] != "" {
		t.Errorf("repo URLs: %v", urls)
	}
}

func TestPipelineListsArtifactsOfCurrentJobs(t *testing.T) {
	e := newEnv(t, nil)
	p := e.add("o/r", "main", false, twoStages)
	soon, gone := time.Now().Add(time.Hour), time.Now().Add(-time.Hour)
	build, test := p.Jobs[0], p.Jobs[1]
	build.Artifacts = []pipeline.Artifact{{Type: "cobertura", Filename: "c.xml", Size: 5, ExpireAt: soon}, {Type: "archive", Filename: "artifacts.zip", Size: 9}}
	test.Artifacts = []pipeline.Artifact{{Type: "archive", Filename: "old.zip", ExpireAt: gone}}
	for _, j := range []*pipeline.Job{build, test} {
		if err := e.st.UpdateJob(j); err != nil {
			t.Fatal(err)
		}
	}
	var got api.PipelineDetail
	e.do(nil, "GET", fmt.Sprintf("/api/v1/pipelines/%d", p.ID), "", &got)
	if len(got.Artifacts) != 2 {
		t.Fatalf("want 2 artifacts, expired left out: %+v", got.Artifacts)
	}
	if a := got.Artifacts[0]; a.JobID != build.ID || a.Type != "archive" || a.Size != 9 || a.ExpireAt != nil {
		t.Errorf("archive must come first: %+v", a)
	}
	if a := got.Artifacts[1]; a.Type != "cobertura" || a.ExpireAt == nil {
		t.Errorf("report second: %+v", a)
	}
}

func TestManualConfirmationInJobJSON(t *testing.T) {
	e := newEnv(t, nil)
	p := e.add("o/r", "main", false, twoStages+"ship: {stage: test, script: [x], when: manual, manual_confirmation: \"Ship it?\"}\n")
	var ship *pipeline.Job
	for _, j := range p.Jobs {
		if j.Name == "ship" {
			ship = j
		}
	}
	var detail api.JobDetail
	e.do(nil, "GET", fmt.Sprintf("/api/v1/jobs/%d", ship.ID), "", &detail)
	if detail.ManualConfirmation != "Ship it?" {
		t.Errorf("job page: %+v", detail.Job)
	}
	var list []api.JobListItem
	e.do(nil, "GET", "/api/v1/jobs?scope=all", "", &list)
	found := ""
	for _, j := range list {
		if j.Name == "ship" {
			found = j.ManualConfirmation
		}
		if j.Name != "ship" && j.ManualConfirmation != "" {
			t.Errorf("%s must not carry a message", j.Name)
		}
	}
	if found != "Ship it?" {
		t.Errorf("jobs list: %q", found)
	}
	var pd api.PipelineDetail
	e.do(nil, "GET", fmt.Sprintf("/api/v1/pipelines/%d", p.ID), "", &pd)
	found = ""
	for _, s := range pd.Stages {
		for _, j := range s.Jobs {
			if j.Name == "ship" {
				found = j.ManualConfirmation
			}
		}
	}
	if found != "Ship it?" {
		t.Errorf("pipeline graph: %q", found)
	}
}

func TestSASTAndDASTReportRoutes(t *testing.T) {
	e := newEnv(t, nil)
	p := e.add("o/r", "main", false, twoStages)
	job := p.Jobs[0]
	for typ, file := range map[string]string{"sast": "gl-sast-report.json", "dast": "gl-dast-report.json"} {
		f, err := os.Open("../coordinator/reports/testdata/" + file)
		if err != nil {
			t.Fatal(err)
		}
		data, err := reports.For(typ).Parse(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if err := e.st.InsertReport(job.ID, typ, data); err != nil {
			t.Fatal(err)
		}
		var byPipeline map[string]map[string]any
		e.do(nil, "GET", fmt.Sprintf("/api/v1/pipelines/%d/report/%s", p.ID, typ), "", &byPipeline)
		var byJob map[string]any
		e.do(nil, "GET", fmt.Sprintf("/api/v1/jobs/%d/report/%s", job.ID, typ), "", &byJob)
		r := byPipeline[fmt.Sprint(job.ID)]
		if r["total"] != float64(2) || byJob["total"] != float64(2) || len(r["vulnerabilities"].([]any)) != 2 {
			t.Errorf("%s: pipeline %v job %v", typ, r, byJob)
		}
		if _, has := r["scanned_resources"]; has != (typ == "dast") {
			t.Errorf("%s: scanned_resources in %v", typ, r)
		}
	}
}

func TestLoadPerformanceReportRoute(t *testing.T) {
	e := newEnv(t, nil)
	p := e.add("o/r", "main", false, twoStages)
	job := p.Jobs[0]
	f, err := os.Open("../coordinator/reports/testdata/k6-summary.json")
	if err != nil {
		t.Fatal(err)
	}
	data, err := reports.For("load_performance").Parse(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.InsertReport(job.ID, "load_performance", data); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Metrics map[string]map[string]float64 `json:"metrics"`
	}
	e.do(nil, "GET", fmt.Sprintf("/api/v1/jobs/%d/report/load_performance", job.ID), "", &got)
	if got.Metrics["http_req_duration"]["p(95)"] != 241.9 {
		t.Errorf("report: %v", got)
	}
}

func TestAccessibilityReportRoute(t *testing.T) {
	e := newEnv(t, nil)
	p := e.add("o/r", "main", false, twoStages)
	job := p.Jobs[0]
	f, err := os.Open("../coordinator/reports/testdata/gl-accessibility.json")
	if err != nil {
		t.Fatal(err)
	}
	data, err := reports.For("accessibility").Parse(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.InsertReport(job.ID, "accessibility", data); err != nil {
		t.Fatal(err)
	}
	var byJob map[string]any
	e.do(nil, "GET", fmt.Sprintf("/api/v1/jobs/%d/report/accessibility", job.ID), "", &byJob)
	if byJob["total"] != float64(3) || len(byJob["pages"].([]any)) != 2 {
		t.Errorf("job report: %v", byJob)
	}
}
