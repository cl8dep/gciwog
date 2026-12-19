package github

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"gciwog/internal/forge"
)

func newTestApp(t *testing.T, api string) *App {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	path := filepath.Join(t.TempDir(), "key.pem")
	os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600)
	app, err := New("42", path, "s3cret")
	if err != nil {
		t.Fatal(err)
	}
	app.api = api
	return app
}

func signed(body, event string) *http.Request {
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write([]byte(body))
	r := httptest.NewRequest("POST", "/hooks/github", strings.NewReader(body))
	r.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	r.Header.Set("X-GitHub-Event", event)
	return r
}

func TestParseWebhook(t *testing.T) {
	app := newTestApp(t, "")
	push := `{"ref":"refs/heads/main","after":"abc","before":"old","repository":{"full_name":"acme/app","default_branch":"main"},"installation":{"id":7},"head_commit":{"message":"Fix it\n\nbody","url":"https://github.com/acme/app/commit/abc","author":{"name":"Ana"}},"sender":{"id":42,"login":"ana","avatar_url":"https://avatars.example/ana"}}`

	ev, err := app.ParseWebhook(signed(push, "push"))
	if err != nil || ev == nil || !reflect.DeepEqual(*ev, forge.Event{Repo: "acme/app", Ref: "main", Sha: "abc", Scope: "7", DefaultBranch: "main", Before: "old", Title: "Fix it", CommitAuthor: "Ana", CommitURL: "https://github.com/acme/app/commit/abc",
		Author: &forge.Author{ID: "42", Login: "ana", Name: "ana", Avatar: "https://avatars.example/ana"}}) {
		t.Fatalf("push: %+v %v", ev, err)
	}

	bad := signed(push, "push")
	bad.Header.Set("X-Hub-Signature-256", "sha256=00")
	if _, err := app.ParseWebhook(bad); err == nil {
		t.Fatal("bad signature accepted")
	}

	for name, r := range map[string]*http.Request{
		"note ref": signed(strings.Replace(push, "refs/heads/main", "refs/notes/x", 1), "push"),
		"deleted":  signed(strings.Replace(push, `"after"`, `"deleted":true,"after"`, 1), "push"),
		"ping":     signed(`{}`, "ping"),
	} {
		if ev, err := app.ParseWebhook(r); ev != nil || err != nil {
			t.Fatalf("%s should be ignored: %+v %v", name, ev, err)
		}
	}
}

func TestAPI(t *testing.T) {
	tokenCalls := 0
	var status map[string]string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/app/installations/7/access_tokens":
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ey") {
				t.Errorf("token request without JWT: %q", r.Header.Get("Authorization"))
			}
			tokenCalls++
			json.NewEncoder(w).Encode(map[string]any{"token": "ghs_x", "expires_at": time.Now().Add(time.Hour)})
		case r.URL.Path == "/repos/acme/app/contents/.gitlab-ci.yml" && r.URL.Query().Get("ref") == "abc":
			io.WriteString(w, "build: {script: [make]}")
		case r.URL.Path == "/repos/acme/app/git/trees/abc" && r.URL.Query().Get("recursive") == "1":
			io.WriteString(w, `{"tree":[{"path":"src","type":"tree"},{"path":"src/main.go","type":"blob"}]}`)
		case r.URL.Path == "/repos/acme/app/compare/old...abc":
			if r.URL.Query().Get("page") == "1" {
				io.WriteString(w, `{"files":[{"filename":"a.go"},{"filename":"b.go","previous_filename":"old.go"}]}`)
			}
		case r.URL.Path == "/repos/acme/lib":
			io.WriteString(w, `{"default_branch":"trunk"}`)
		case r.URL.Path == "/repos/acme/lib/commits/trunk":
			io.WriteString(w, `{"sha":"def","html_url":"https://github.com/acme/lib/commit/def","commit":{"message":"Lib\n\nbody","author":{"name":"Bo"}}}`)
		case r.URL.Path == "/repos/acme/lib/contents/x.yml" && r.URL.RawQuery == "":
			io.WriteString(w, "lib")
		case r.URL.Path == "/repos/acme/app/contents/missing":
			http.NotFound(w, r)
		case r.Method == "POST" && r.URL.Path == "/repos/acme/app/statuses/abc":
			if r.Header.Get("Authorization") != "Bearer ghs_x" {
				t.Errorf("status without installation token")
			}
			json.NewDecoder(r.Body).Decode(&status)
			w.WriteHeader(http.StatusCreated)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.Error(w, "unexpected", 500)
		}
	}))
	defer api.Close()
	app := newTestApp(t, api.URL)
	ev := forge.Event{Repo: "acme/app", Ref: "main", Sha: "abc", Scope: "7"}

	data, err := app.ReadFile(ev, ".gitlab-ci.yml")
	if err != nil || string(data) != "build: {script: [make]}" {
		t.Fatalf("ReadFile: %q %v", data, err)
	}
	if _, err := app.ReadFile(ev, "missing"); err != forge.ErrNotFound {
		t.Fatalf("missing file: %v", err)
	}
	if files, err := app.ListFiles(ev); err != nil || strings.Join(files, ",") != "src/main.go" {
		t.Fatalf("ListFiles: %v %v", files, err)
	}
	if files, err := app.ChangedFiles(ev, "old"); err != nil || strings.Join(files, ",") != "a.go,b.go,old.go" {
		t.Fatalf("ChangedFiles: %v %v", files, err)
	}
	lib, err := app.Resolve(forge.Event{Repo: "acme/lib", Scope: "7"})
	if err != nil || lib.Ref != "trunk" || lib.Sha != "def" || lib.Title != "Lib" || lib.CommitAuthor != "Bo" {
		t.Fatalf("Resolve: %+v %v", lib, err)
	}
	if data, err := app.ReadFile(forge.Event{Repo: "acme/lib", Scope: "7"}, "x.yml"); err != nil || string(data) != "lib" {
		t.Fatalf("ReadFile on the default branch: %q %v", data, err)
	}
	if u, _ := app.CloneURL(ev); u != "https://x-access-token:ghs_x@github.com/acme/app.git" {
		t.Fatalf("CloneURL: %s", u)
	}
	if err := app.SetStatus(ev, forge.Status{Context: "gciwog/build", State: "failed", Description: "failed", TargetURL: "http://ci/jobs/1"}); err != nil {
		t.Fatal(err)
	}
	if status["state"] != "failure" || status["context"] != "gciwog/build" || status["target_url"] != "http://ci/jobs/1" {
		t.Fatalf("status body: %v", status)
	}
	if tokenCalls != 1 {
		t.Fatalf("installation token should be cached, got %d requests", tokenCalls)
	}
}

func TestLogin(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("code") != "the-code" || r.Form.Get("client_secret") != "cs" || r.Form.Get("redirect_uri") != "http://ci/auth/callback" {
			w.Write([]byte(`{"error":"bad_verification_code","error_description":"nope"}`))
			return
		}
		w.Write([]byte(`{"access_token":"ghu_user"}`))
	})
	authed := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer ghu_user" {
				http.Error(w, "unauthorized", 401)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /user", authed(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"login":"ana","name":""}`))
	}))
	mux.HandleFunc("GET /user/installations", authed(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"installations":[{"id":7}]}`))
	}))
	mux.HandleFunc("GET /user/installations/7/repositories", authed(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"repositories":[
			{"full_name":"acme/app","permissions":{"pull":true,"push":true}},
			{"full_name":"acme/docs","permissions":{"pull":true,"push":false}},
			{"full_name":"acme/none","permissions":{"pull":false,"push":false}}]}`))
	}))
	ts := httptest.NewServer(mux)
	defer ts.Close()
	app := newTestApp(t, ts.URL)
	app.web = ts.URL
	app.EnableLogin("cid", "cs")

	if u := app.AuthURL("st", "http://ci/auth/callback"); u != ts.URL+"/login/oauth/authorize?client_id=cid&redirect_uri=http%3A%2F%2Fci%2Fauth%2Fcallback&state=st" {
		t.Fatalf("auth url: %s", u)
	}
	u, err := app.Login("the-code", "http://ci/auth/callback")
	if err != nil {
		t.Fatal(err)
	}
	if u.Login != "ana" || u.Name != "ana" || len(u.Repos) != 2 || u.Repos["acme/app"] != forge.Write || u.Repos["acme/docs"] != forge.Read {
		t.Fatalf("user: %+v", u)
	}
	if _, err := app.Login("wrong", "http://ci/auth/callback"); err == nil || !strings.Contains(err.Error(), "bad_verification_code") {
		t.Fatalf("bad code: %v", err)
	}
}

func TestPullRequests(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /app/installations/7/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"token":"ghs_x","expires_at":"` + time.Now().Add(time.Hour).Format(time.RFC3339) + `"}`))
	})
	mux.HandleFunc("GET /repos/acme/app/commits/def", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"sha":"def","commit":{"message":"Add login\n\nbody","author":{"name":"Ana"}},"html_url":"https://github.com/acme/app/commit/def"}`))
	})
	mux.HandleFunc("GET /repos/acme/app/pulls", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("head") != "acme:feature" || r.URL.Query().Get("state") != "open" {
			w.Write([]byte(`[]`))
			return
		}
		w.Write([]byte(`[{"number":3},{"number":5}]`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	app := newTestApp(t, ts.URL)

	pr := func(action, headRepo string) string {
		return `{"action":"` + action + `","number":3,"installation":{"id":7},"repository":{"default_branch":"main"},
			"pull_request":{"title":"Login","html_url":"https://github.com/acme/app/pull/3","draft":true,"labels":[{"name":"ui"},{"name":"auth"}],
			"head":{"ref":"feature","sha":"def","repo":{"full_name":"` + headRepo + `"}},
			"base":{"ref":"main","sha":"aaa","repo":{"full_name":"acme/app"}}}}`
	}
	ev, err := app.ParseWebhook(signed(pr("synchronize", "acme/app"), "pull_request"))
	if err != nil || ev == nil {
		t.Fatalf("pull request: %v %v", ev, err)
	}
	want := forge.Event{Repo: "acme/app", Ref: "feature", Sha: "def", Scope: "7", DefaultBranch: "main",
		Title: "Add login", CommitAuthor: "Ana", CommitURL: "https://github.com/acme/app/commit/def",
		MergeRequest: &forge.MergeRequest{IID: 3, Title: "Login", URL: "https://github.com/acme/app/pull/3", TargetBranch: "main", TargetSha: "aaa", Labels: []string{"ui", "auth"}, Draft: true}}
	if !reflect.DeepEqual(*ev, want) {
		t.Fatalf("pull request:\n got %+v %+v\nwant %+v %+v", *ev, ev.MergeRequest, want, want.MergeRequest)
	}
	if ev, err := app.ParseWebhook(signed(pr("opened", "mallory/app"), "pull_request")); err != nil || ev == nil || ev.Fork != "mallory/app" || ev.Repo != "acme/app" {
		t.Errorf("fork: %+v %v", ev, err)
	}
	for name, body := range map[string]string{"closed": pr("closed", "acme/app"), "labeled": pr("labeled", "acme/app")} {
		if ev, err := app.ParseWebhook(signed(body, "pull_request")); err != nil || ev != nil {
			t.Errorf("%s: %+v %v", name, ev, err)
		}
	}
	if open, err := app.OpenMergeRequests(forge.Event{Repo: "acme/app", Ref: "feature", Scope: "7"}); err != nil || !reflect.DeepEqual(open, []int{3, 5}) {
		t.Fatalf("open merge requests: %v %v", open, err)
	}
}

func TestTagsAndReleases(t *testing.T) {
	var calls []string
	var release map[string]string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /app/installations/7/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"token":"ghs_x","expires_at":"` + time.Now().Add(time.Hour).Format(time.RFC3339) + `"}`))
	})
	mux.HandleFunc("GET /repos/acme/app/git/tags/tagobj", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"message":"Version 1\n-----BEGIN SSH SIGNATURE-----\nabc\n-----END SSH SIGNATURE-----\n"}`))
	})
	mux.HandleFunc("GET /repos/acme/app/git/ref/tags/{tag}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("tag") == "v1" {
			w.Write([]byte(`{}`))
			return
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("GET /repos/acme/app/commits/main", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"sha":"c2","commit":{"message":"x"}}`))
	})
	mux.HandleFunc("POST /repos/acme/app/git/tags", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		calls = append(calls, "tag "+b["tag"]+" "+b["object"]+" "+b["message"])
		w.Write([]byte(`{"sha":"newobj"}`))
	})
	mux.HandleFunc("POST /repos/acme/app/git/refs", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		calls = append(calls, "ref "+b["ref"]+" "+b["sha"])
	})
	mux.HandleFunc("POST /repos/acme/app/releases", func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&release)
		calls = append(calls, "release "+release["tag_name"])
		w.Write([]byte(`{"html_url":"https://github.com/acme/app/releases/` + release["tag_name"] + `"}`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	app := newTestApp(t, ts.URL)

	push := func(ref, after string) string {
		return `{"ref":"` + ref + `","after":"` + after + `","before":"0000","installation":{"id":7},
			"repository":{"full_name":"acme/app","default_branch":"main"},
			"head_commit":{"id":"c1","message":"Ship it","author":{"name":"Ana"}}}`
	}
	ev, err := app.ParseWebhook(signed(push("refs/tags/v1", "c1"), "push"))
	if err != nil || ev == nil || !ev.Tag || ev.Ref != "v1" || ev.Sha != "c1" || ev.TagMessage != "" {
		t.Fatalf("lightweight tag: %+v %v", ev, err)
	}
	ev, err = app.ParseWebhook(signed(push("refs/tags/v1", "tagobj"), "push"))
	if err != nil || ev == nil || ev.Sha != "c1" || ev.TagMessage != "Version 1" {
		t.Fatalf("annotated tag: %+v %v", ev, err)
	}

	url, err := app.CreateRelease(*ev, forge.Release{TagName: "v1", Description: "Notes",
		Links: []forge.ReleaseLink{{Name: "Binary", URL: "https://x/bin"}}})
	if err != nil || url != "https://github.com/acme/app/releases/v1" {
		t.Fatalf("release on a tag: %q %v", url, err)
	}
	if release["target_commitish"] != "c1" || release["name"] != "v1" || release["body"] != "Notes\n\n**Assets**\n\n- [Binary](https://x/bin)" {
		t.Fatalf("release body: %+v", release)
	}
	// An existing tag keeps its own message: nothing is created besides the release.
	if _, err := app.CreateRelease(*ev, forge.Release{TagName: "v1", TagMessage: "ignored"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.CreateRelease(*ev, forge.Release{TagName: "v2", TagMessage: "Second", Ref: "main"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"release v1", "release v1", "tag v2 c2 Second", "ref refs/tags/v2 newobj", "release v2"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls:\n got %q\nwant %q", calls, want)
	}
}
