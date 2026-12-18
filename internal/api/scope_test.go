package api_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

type scopeVar struct {
	ID                         int64
	Forge, Org, Repo, Env, Key string
	Value                      string
}

func rawGet(t *testing.T, e *env, path string) string {
	t.Helper()
	resp, err := http.Get(e.url + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

// Use case: an admin registers forges' orgs and repos, and lists them per forge or across all forges.
func TestForgeRegistry(t *testing.T) {
	e := newEnvWith(t, nil, nil, map[string]string{"github": "", "forgejo": "https://git.example"})

	var forges []struct{ ID, URL string }
	e.do(nil, "GET", "/api/v1/forges", "", &forges)
	if len(forges) != 2 {
		t.Fatalf("forges: %+v", forges)
	}
	for _, f := range forges {
		if f.ID == "forgejo" && f.URL != "https://git.example" || f.ID == "github" && f.URL != "" {
			t.Errorf("forge %+v", f)
		}
	}

	for path, body := range map[string]string{
		"/api/v1/orgs":  `{"forge":"github"}`,
		"/api/v1/repos": `{"forge":"github","name":"app"}`,
	} {
		if resp := e.do(nil, "POST", path, body, nil); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("POST %s missing fields: %d, want 400", path, resp.StatusCode)
		}
	}
	if resp := e.do(nil, "POST", "/api/v1/orgs", `{"forge":"github","name":"acme"}`, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("create org: %d", resp.StatusCode)
	}
	// Creating again is idempotent and sets the display name.
	if resp := e.do(nil, "POST", "/api/v1/orgs", `{"forge":"github","name":"acme","display_name":"Acme Corp"}`, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("recreate org: %d", resp.StatusCode)
	}
	// A repo creates its org when missing.
	e.do(nil, "POST", "/api/v1/repos", `{"forge":"forgejo","org":"infra","name":"tf"}`, nil)
	e.do(nil, "POST", "/api/v1/repos", `{"forge":"github","org":"acme","name":"web"}`, nil)
	e.do(nil, "POST", "/api/v1/repos", `{"forge":"github","org":"acme","name":"api"}`, nil)
	if resp := e.do(nil, "POST", "/api/v1/repos", `{"forge":"github","org":"acme","name":"api"}`, nil); resp.StatusCode != http.StatusNoContent {
		t.Errorf("recreate repo is idempotent: %d", resp.StatusCode)
	}

	var orgs []struct {
		Forge, Name string
		DisplayName string `json:"display_name"`
	}
	e.do(nil, "GET", "/api/v1/orgs?forge=github", "", &orgs)
	if len(orgs) != 1 || orgs[0].DisplayName != "Acme Corp" {
		t.Errorf("github orgs: %+v", orgs)
	}
	if resp := e.do(nil, "GET", "/api/v1/orgs", "", nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("orgs without forge: %d, want 400", resp.StatusCode)
	}
	orgs = nil
	e.do(nil, "GET", "/api/v1/orgs/all", "", &orgs)
	if len(orgs) != 2 || orgs[0].Forge != "forgejo" || orgs[1].Name != "acme" {
		t.Errorf("all orgs, ordered by forge: %+v", orgs)
	}

	var repos []struct{ Forge, Org, Name string }
	e.do(nil, "GET", "/api/v1/repos?forge=github&org=acme", "", &repos)
	if len(repos) != 2 || repos[0].Name != "api" || repos[1].Name != "web" {
		t.Errorf("acme repos, ordered by name: %+v", repos)
	}
	if resp := e.do(nil, "GET", "/api/v1/repos?forge=github", "", nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("repos without org: %d, want 400", resp.StatusCode)
	}
	repos = nil
	e.do(nil, "GET", "/api/v1/repos/all", "", &repos)
	if len(repos) != 3 || repos[0].Forge != "forgejo" {
		t.Errorf("all repos: %+v", repos)
	}
}

// Use case: variables are managed independently at forge, org and repo level.
func TestScopeVarsAtEveryLevel(t *testing.T) {
	e := newEnv(t, nil)
	levels := map[string]string{
		"forge": "forge=f",
		"org":   "forge=f&org=o",
		"repo":  "forge=f&org=o&repo=r",
	}
	ids := map[string]int64{}
	for level, q := range levels {
		var v scopeVar
		body := fmt.Sprintf(`{"key":"LEVEL","value":%q}`, level)
		if resp := e.do(nil, "POST", "/api/v1/vars?"+q, body, &v); resp.StatusCode != http.StatusCreated {
			t.Fatalf("%s create: %d", level, resp.StatusCode)
		}
		ids[level] = v.ID
	}
	// Each level lists only its own row, never its parents' or children's.
	for level, q := range levels {
		var got []scopeVar
		e.do(nil, "GET", "/api/v1/vars?"+q, "", &got)
		if len(got) != 1 || got[0].Value != level {
			t.Errorf("%s list: %+v", level, got)
		}
	}
	if resp := e.do(nil, "GET", "/api/v1/vars", "", nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("list without forge: %d, want 400", resp.StatusCode)
	}

	path := fmt.Sprintf("/api/v1/vars/%d", ids["org"])
	if resp := e.do(nil, "PUT", path, `{"key":"RENAMED","value":"v2"}`, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("update: %d", resp.StatusCode)
	}
	var got []scopeVar
	e.do(nil, "GET", "/api/v1/vars?forge=f&org=o", "", &got)
	if len(got) != 1 || got[0].Key != "RENAMED" || got[0].Value != "v2" {
		t.Errorf("after update: %+v", got)
	}
	for body, want := range map[string]int{
		`{"value":"x"}`:            http.StatusBadRequest, // key required
		`{"key":"bad key"}`:        http.StatusBadRequest,
		`{"key":"CI_X"}`:           http.StatusBadRequest,
		`{"key":"A","env":"prod"}`: http.StatusBadRequest, // env only on repo variables
		`not json`:                 http.StatusBadRequest,
	} {
		if resp := e.do(nil, "PUT", path, body, nil); resp.StatusCode != want {
			t.Errorf("update %s: %d, want %d", body, resp.StatusCode, want)
		}
	}
	if resp := e.do(nil, "PUT", "/api/v1/vars/abc", `{"key":"A"}`, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("update with a non-numeric id: %d, want 404", resp.StatusCode)
	}
	// Renaming onto a key that exists at the same scope conflicts.
	var other scopeVar
	e.do(nil, "POST", "/api/v1/vars?forge=f&org=o", `{"key":"OTHER"}`, &other)
	if resp := e.do(nil, "PUT", fmt.Sprintf("/api/v1/vars/%d", other.ID), `{"key":"RENAMED"}`, nil); resp.StatusCode != http.StatusConflict {
		t.Errorf("rename onto existing key: %d, want 409", resp.StatusCode)
	}

	if resp := e.do(nil, "DELETE", path, "", nil); resp.StatusCode != http.StatusNoContent {
		t.Errorf("delete: %d", resp.StatusCode)
	}
	if resp := e.do(nil, "DELETE", path, "", nil); resp.StatusCode != http.StatusNoContent {
		t.Errorf("delete is idempotent: %d", resp.StatusCode)
	}
	if resp := e.do(nil, "DELETE", "/api/v1/vars/abc", "", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("delete with a non-numeric id: %d, want 404", resp.StatusCode)
	}
	if resp := e.do(nil, "POST", "/api/v1/vars?forge=f", `not json`, nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("create with bad json: %d, want 400", resp.StatusCode)
	}
}

// Use case: secrets are stored encrypted and their value never leaves the server.
func TestScopeSecretsLifecycle(t *testing.T) {
	e := newEnvWith(t, nil, bytes.Repeat([]byte{9}, 32), nil)
	repo := "forge=f&org=o&repo=r"
	e.do(nil, "POST", "/api/v1/environments?"+repo, `{"name":"prod"}`, nil)

	var s struct{ ID int64 }
	if resp := e.do(nil, "POST", "/api/v1/secrets?"+repo, `{"key":"TOKEN","value":"s3cret"}`, &s); resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d", resp.StatusCode)
	}
	for body, want := range map[string]int{
		`{"key":"TOKEN2"}`:                        http.StatusBadRequest, // value required on create
		`{"key":"CI_TOKEN","value":"x"}`:          http.StatusBadRequest,
		`{"key":"T","value":"x","env":"missing"}`: http.StatusBadRequest,
		`{"key":"TOKEN","value":"again"}`:         http.StatusConflict,
		`nope`:                                    http.StatusBadRequest,
	} {
		if resp := e.do(nil, "POST", "/api/v1/secrets?"+repo, body, nil); resp.StatusCode != want {
			t.Errorf("create %s: %d, want %d", body, resp.StatusCode, want)
		}
	}
	if resp := e.do(nil, "POST", "/api/v1/secrets?forge=f&repo=r", `{"key":"T","value":"x"}`, nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("create with repo but no org: %d, want 400", resp.StatusCode)
	}

	list := rawGet(t, e, "/api/v1/secrets?"+repo)
	if !strings.Contains(list, `"TOKEN"`) || strings.Contains(list, "s3cret") || strings.Contains(list, "value") {
		t.Errorf("list must not carry the value: %s", list)
	}

	path := fmt.Sprintf("/api/v1/secrets/%d", s.ID)
	decrypted := func() (string, string) {
		got, err := e.st.ScopeSecrets("f", "o", "r", "prod")
		if err != nil || len(got) != 1 {
			t.Fatalf("decrypt: %+v %v", got, err)
		}
		return got[0].Value, got[0].Env
	}
	if resp := e.do(nil, "PUT", path, `{"key":"TOKEN","value":"rotated"}`, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("update value: %d", resp.StatusCode)
	}
	if v, _ := decrypted(); v != "rotated" {
		t.Errorf("after update value = %q", v)
	}
	if resp := e.do(nil, "PUT", path, `{"key":"TOKEN","value":"","env":"prod"}`, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("blank update: %d", resp.StatusCode)
	}
	if v, env := decrypted(); v != "rotated" || env != "prod" {
		t.Errorf("blank update must keep the value and move env: %q %q", v, env)
	}
	for body, want := range map[string]int{
		`{"key":"TOKEN","env":"staging"}`: http.StatusBadRequest,
		`{"key":"bad key"}`:               http.StatusBadRequest,
		`{"value":"x"}`:                   http.StatusBadRequest,
	} {
		if resp := e.do(nil, "PUT", path, body, nil); resp.StatusCode != want {
			t.Errorf("update %s: %d, want %d", body, resp.StatusCode, want)
		}
	}
	if resp := e.do(nil, "PUT", "/api/v1/secrets/9999", `{"key":"T"}`, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("update missing: %d, want 404", resp.StatusCode)
	}
	if resp := e.do(nil, "PUT", "/api/v1/secrets/abc", `{"key":"T"}`, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("update with a non-numeric id: %d, want 404", resp.StatusCode)
	}
	if resp := e.do(nil, "GET", "/api/v1/secrets", "", nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("list without forge: %d, want 400", resp.StatusCode)
	}

	if resp := e.do(nil, "DELETE", path, "", nil); resp.StatusCode != http.StatusNoContent {
		t.Errorf("delete: %d", resp.StatusCode)
	}
	if resp := e.do(nil, "DELETE", "/api/v1/secrets/abc", "", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("delete with a non-numeric id: %d, want 404", resp.StatusCode)
	}
	if got := rawGet(t, e, "/api/v1/secrets?"+repo); got != "[]" {
		t.Errorf("after delete: %s", got)
	}
}

// Use case: environments are listed per repo and only their description can change.
func TestEnvironmentListAndUpdate(t *testing.T) {
	e := newEnv(t, nil)
	q := "/api/v1/environments?forge=f&org=o&repo=r"
	var created struct{ ID int64 }
	e.do(nil, "POST", q, `{"name":"staging","description":"pre"}`, &created)
	e.do(nil, "POST", q, `{"name":"production"}`, nil)
	e.do(nil, "POST", "/api/v1/environments?forge=f&org=o&repo=other", `{"name":"elsewhere"}`, nil)
	if resp := e.do(nil, "POST", q, `{"description":"no name"}`, nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("create without name: %d, want 400", resp.StatusCode)
	}

	path := fmt.Sprintf("/api/v1/environments/%d", created.ID)
	if resp := e.do(nil, "PUT", path, `{"name":"renamed","description":"pre-production"}`, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("update: %d", resp.StatusCode)
	}
	if resp := e.do(nil, "PUT", path, `nope`, nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("update with bad json: %d, want 400", resp.StatusCode)
	}
	if resp := e.do(nil, "PUT", "/api/v1/environments/abc", `{}`, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("update with a non-numeric id: %d, want 404", resp.StatusCode)
	}
	if resp := e.do(nil, "DELETE", "/api/v1/environments/abc", "", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("delete with a non-numeric id: %d, want 404", resp.StatusCode)
	}
	var envs []struct{ Name, Description string }
	e.do(nil, "GET", q, "", &envs)
	if len(envs) != 2 || envs[0].Name != "production" || envs[1].Name != "staging" || envs[1].Description != "pre-production" {
		t.Errorf("list (sorted, name immutable, this repo only): %+v", envs)
	}
	if resp := e.do(nil, "GET", "/api/v1/environments?forge=f&org=o", "", nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("list without repo: %d, want 400", resp.StatusCode)
	}
}

// Use case: when the database is unavailable every endpoint answers 500 instead of panicking.
func TestScopeEndpointsWhenDatabaseIsDown(t *testing.T) {
	e := newEnvWith(t, nil, bytes.Repeat([]byte{9}, 32), map[string]string{"f": ""})
	e.st.Close()
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/api/v1/vars?forge=f", ""},
		{"POST", "/api/v1/vars?forge=f", `{"key":"A"}`},
		{"POST", "/api/v1/vars?forge=f&org=o&repo=r", `{"key":"A","env":"prod"}`},
		{"PUT", "/api/v1/vars/1", `{"key":"A"}`},
		{"DELETE", "/api/v1/vars/1", ""},
		{"GET", "/api/v1/secrets?forge=f", ""},
		{"POST", "/api/v1/secrets?forge=f", `{"key":"A","value":"v"}`},
		{"PUT", "/api/v1/secrets/1", `{"key":"A"}`},
		{"DELETE", "/api/v1/secrets/1", ""},
		{"GET", "/api/v1/environments?forge=f&org=o&repo=r", ""},
		{"POST", "/api/v1/environments?forge=f&org=o&repo=r", `{"name":"prod"}`},
		{"PUT", "/api/v1/environments/1", `{"description":"d"}`},
		{"DELETE", "/api/v1/environments/1", ""},
		{"POST", "/api/v1/orgs", `{"forge":"f","name":"o"}`},
		{"POST", "/api/v1/repos", `{"forge":"f","org":"o","name":"r"}`},
		{"GET", "/api/v1/orgs?forge=f", ""},
		{"GET", "/api/v1/orgs/all", ""},
		{"GET", "/api/v1/repos?forge=f&org=o", ""},
		{"GET", "/api/v1/repos/all", ""},
	} {
		if resp := e.do(nil, c.method, c.path, c.body, nil); resp.StatusCode != http.StatusInternalServerError {
			t.Errorf("%s %s: %d, want 500", c.method, c.path, resp.StatusCode)
		}
	}
}
