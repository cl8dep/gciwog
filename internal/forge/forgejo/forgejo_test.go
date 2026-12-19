package forgejo

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"gciwog/internal/forge"
)

func newTestForge(t *testing.T, api string) *Forge {
	if api == "" {
		api = "http://unused"
	}
	f, err := New(api, "s3cret", "bot-token")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func signed(body, event string) *http.Request {
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write([]byte(body))
	r := httptest.NewRequest("POST", "/hooks/forgejo", strings.NewReader(body))
	r.Header.Set("X-Gitea-Signature", hex.EncodeToString(mac.Sum(nil)))
	r.Header.Set("X-Gitea-Event", event)
	return r
}

func TestParseWebhook(t *testing.T) {
	f := newTestForge(t, "")
	push := `{"ref":"refs/heads/main","after":"abc","before":"old","deleted":false,"repository":{"full_name":"acme/app","default_branch":"main"},"pusher":{"id":42,"login":"ana","avatar_url":"https://avatars.example/ana"},"head_commit":{"id":"abc","message":"Fix it\n\nbody","url":"https://codeberg.org/acme/app/commit/abc","author":{"name":"Ana"}}}`

	ev, err := f.ParseWebhook(signed(push, "push"))
	if err != nil || ev == nil || !reflect.DeepEqual(*ev, forge.Event{
		Repo: "acme/app", Ref: "main", Sha: "abc", Before: "old", DefaultBranch: "main",
		Title: "Fix it", CommitAuthor: "Ana", CommitURL: "https://codeberg.org/acme/app/commit/abc",
		Author: &forge.Author{ID: "42", Login: "ana", Name: "ana", Avatar: "https://avatars.example/ana"},
	}) {
		t.Fatalf("push: %+v %v", ev, err)
	}

	bad := signed(push, "push")
	bad.Header.Set("X-Gitea-Signature", "00")
	if _, err := f.ParseWebhook(bad); err == nil {
		t.Fatal("bad signature accepted")
	}

	for name, r := range map[string]*http.Request{
		"note ref": signed(strings.Replace(push, "refs/heads/main", "refs/notes/x", 1), "push"),
		"deleted":  signed(strings.Replace(push, `"deleted":false`, `"deleted":true`, 1), "push"),
		"ping":     signed(`{}`, "ping"),
	} {
		if ev, err := f.ParseWebhook(r); ev != nil || err != nil {
			t.Fatalf("%s should be ignored: %+v %v", name, ev, err)
		}
	}
}

func TestAPI(t *testing.T) {
	var status map[string]string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/repos/acme/app/contents/.gitlab-ci.yml", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token bot-token" {
			http.Error(w, "unauthorized", 401)
			return
		}
		if r.URL.Query().Get("ref") != "abc" {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{
			"content": base64.StdEncoding.EncodeToString([]byte("build: {script: [make]}")),
		})
	})
	mux.HandleFunc("GET /api/v1/repos/acme/app/contents/missing", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	mux.HandleFunc("GET /api/v1/repos/acme/app/git/trees/abc", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"tree": []map[string]string{{"path": "src", "type": "tree"}, {"path": "src/main.go", "type": "blob"}},
		})
	})
	mux.HandleFunc("GET /api/v1/repos/acme/app/compare/old...abc", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"diffs": map[string]any{
				"files": []map[string]string{
					{"name": "a.go", "old_name": ""},
					{"name": "b.go", "old_name": "old.go"},
				},
			},
		})
	})
	mux.HandleFunc("GET /api/v1/repos/acme/lib", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"default_branch": "trunk"})
	})
	mux.HandleFunc("GET /api/v1/repos/acme/lib/git/commits/trunk", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"sha":      "def",
			"html_url": "https://codeberg.org/acme/lib/commit/def",
			"commit":   map[string]any{"message": "Lib\n\nbody", "author": map[string]string{"name": "Bo"}},
		})
	})
	mux.HandleFunc("POST /api/v1/repos/acme/app/statuses/abc", func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&status)
		w.WriteHeader(http.StatusCreated)
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	f := newTestForge(t, ts.URL)
	ev := forge.Event{Repo: "acme/app", Ref: "main", Sha: "abc"}

	data, err := f.ReadFile(ev, ".gitlab-ci.yml")
	if err != nil || string(data) != "build: {script: [make]}" {
		t.Fatalf("ReadFile: %q %v", data, err)
	}
	if _, err := f.ReadFile(ev, "missing"); err != forge.ErrNotFound {
		t.Fatalf("missing file: %v", err)
	}
	if files, err := f.ListFiles(ev); err != nil || strings.Join(files, ",") != "src/main.go" {
		t.Fatalf("ListFiles: %v %v", files, err)
	}
	if files, err := f.ChangedFiles(ev, "old"); err != nil || strings.Join(files, ",") != "a.go,b.go,old.go" {
		t.Fatalf("ChangedFiles: %v %v", files, err)
	}
	lib, err := f.Resolve(forge.Event{Repo: "acme/lib"})
	if err != nil || lib.Ref != "trunk" || lib.Sha != "def" || lib.Title != "Lib" || lib.CommitAuthor != "Bo" {
		t.Fatalf("Resolve: %+v %v", lib, err)
	}
	if u, _ := f.CloneURL(ev); u != ts.URL+"/acme/app.git" || !strings.Contains(u, "oauth2:bot-token@") {
		// CloneURL embeds credentials in the URL
		cloneURL, _ := f.CloneURL(ev)
		if !strings.Contains(cloneURL, "oauth2:bot-token@") {
			t.Fatalf("CloneURL missing credentials: %s", cloneURL)
		}
	}
	if err := f.SetStatus(ev, forge.Status{Context: "gciwog/build", State: "failed", Description: "failed", TargetURL: "http://ci/jobs/1"}); err != nil {
		t.Fatal(err)
	}
	if status["state"] != "failure" || status["context"] != "gciwog/build" || status["target_url"] != "http://ci/jobs/1" {
		t.Fatalf("status body: %v", status)
	}
}

func TestLogin(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("code") != "the-code" || r.Form.Get("client_secret") != "cs" {
			json.NewEncoder(w).Encode(map[string]string{"error": "bad_code"})
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"access_token": "user-token"})
	})
	authed := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "token user-token" {
				http.Error(w, "unauthorized", 401)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /api/v1/user", authed(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"login": "ana", "full_name": ""})
	}))
	mux.HandleFunc("GET /api/v1/user/repos", authed(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{
			{"full_name": "acme/app", "permissions": map[string]bool{"push": true, "pull": true}},
			{"full_name": "acme/docs", "permissions": map[string]bool{"push": false, "pull": true}},
			{"full_name": "acme/none", "permissions": map[string]bool{"push": false, "pull": false}},
		})
	}))
	ts := httptest.NewServer(mux)
	defer ts.Close()

	f := newTestForge(t, ts.URL)
	f.EnableLogin("cid", "cs")

	if u := f.AuthURL("st", "http://ci/auth/callback"); u != ts.URL+"/login/oauth/authorize?client_id=cid&redirect_uri=http%3A%2F%2Fci%2Fauth%2Fcallback&response_type=code&state=st" {
		t.Fatalf("auth url: %s", u)
	}
	u, err := f.Login("the-code", "http://ci/auth/callback")
	if err != nil {
		t.Fatal(err)
	}
	if u.Login != "ana" || u.Name != "ana" || len(u.Repos) != 2 || u.Repos["acme/app"] != forge.Write || u.Repos["acme/docs"] != forge.Read {
		t.Fatalf("user: %+v", u)
	}
	if _, err := f.Login("wrong", "http://ci/auth/callback"); err == nil || !strings.Contains(err.Error(), "bad_code") {
		t.Fatalf("bad code: %v", err)
	}
}

func TestRelease(t *testing.T) {
	var calls []string
	var releaseBody map[string]string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/repos/acme/app/tags/v1", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"name": "v1"})
	})
	mux.HandleFunc("GET /api/v1/repos/acme/app/tags/v2", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	mux.HandleFunc("GET /api/v1/repos/acme/app/git/commits/main", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"sha":    "c2",
			"commit": map[string]any{"message": "x", "author": map[string]string{"name": "Ana"}},
		})
	})
	mux.HandleFunc("POST /api/v1/repos/acme/app/tags", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		calls = append(calls, "tag "+b["tag_name"]+" "+b["target"]+" "+b["message"])
	})
	mux.HandleFunc("POST /api/v1/repos/acme/app/releases", func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&releaseBody)
		calls = append(calls, "release "+releaseBody["tag_name"])
		json.NewEncoder(w).Encode(map[string]string{"html_url": "https://codeberg.org/acme/app/releases/tag/" + releaseBody["tag_name"]})
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	f := newTestForge(t, ts.URL)
	ev := forge.Event{Repo: "acme/app", Sha: "c1"}

	// Tag already exists: no tag creation, just release.
	u, err := f.CreateRelease(ev, forge.Release{TagName: "v1", Description: "Notes", Links: []forge.ReleaseLink{{Name: "Binary", URL: "https://x/bin"}}})
	if err != nil || u != "https://codeberg.org/acme/app/releases/tag/v1" {
		t.Fatalf("release on existing tag: %q %v", u, err)
	}
	if releaseBody["body"] != "Notes\n\n**Assets**\n\n- [Binary](https://x/bin)" {
		t.Fatalf("release body: %q", releaseBody["body"])
	}

	// Tag does not exist: create annotated tag then release.
	if _, err := f.CreateRelease(ev, forge.Release{TagName: "v2", TagMessage: "Second", Ref: "main"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"release v1", "tag v2 c2 Second", "release v2"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls:\n got %q\nwant %q", calls, want)
	}
}

func TestPullRequests(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/repos/acme/app/git/commits/def", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"sha":      "def",
			"html_url": "https://codeberg.org/acme/app/commit/def",
			"commit":   map[string]any{"message": "Add login\n\nbody", "author": map[string]string{"name": "Ana"}},
		})
	})
	mux.HandleFunc("GET /api/v1/repos/acme/app/pulls", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("head") != "acme:feature" || r.URL.Query().Get("state") != "open" {
			json.NewEncoder(w).Encode([]int{})
			return
		}
		json.NewEncoder(w).Encode([]map[string]int{{"number": 3}, {"number": 5}})
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	f := newTestForge(t, ts.URL)

	pr := func(action, headRepo string) string {
		return `{"action":"` + action + `","number":3,"repository":{"default_branch":"main"},` +
			`"pull_request":{"title":"Login","html_url":"https://codeberg.org/acme/app/pulls/3","is_draft":true,` +
			`"labels":[{"name":"ui"},{"name":"auth"}],` +
			`"head":{"ref":"feature","sha":"def","repo":{"full_name":"` + headRepo + `"}},` +
			`"base":{"ref":"main","sha":"aaa","repo":{"full_name":"acme/app"}}},` +
			`"sender":{"id":0,"login":"","avatar_url":""}}`
	}
	ev, err := f.ParseWebhook(signed(pr("synchronized", "acme/app"), "pull_request"))
	if err != nil || ev == nil {
		t.Fatalf("pull request: %v %v", ev, err)
	}
	want := forge.Event{
		Repo: "acme/app", Ref: "feature", Sha: "def", DefaultBranch: "main",
		Title: "Add login", CommitAuthor: "Ana", CommitURL: "https://codeberg.org/acme/app/commit/def",
		MergeRequest: &forge.MergeRequest{IID: 3, Title: "Login", URL: "https://codeberg.org/acme/app/pulls/3", TargetBranch: "main", TargetSha: "aaa", Labels: []string{"ui", "auth"}, Draft: true},
	}
	if !reflect.DeepEqual(*ev, want) {
		t.Fatalf("pull request:\n got %+v\nwant %+v", *ev, want)
	}
	if ev, err := f.ParseWebhook(signed(pr("closed", "acme/app"), "pull_request")); err != nil || ev != nil {
		t.Errorf("closed: %+v %v", ev, err)
	}
	// A fork's pull request goes on to the coordinator, which applies the fork policy.
	if ev, err := f.ParseWebhook(signed(pr("opened", "mallory/app"), "pull_request")); err != nil || ev == nil || ev.Fork != "mallory/app" || ev.Repo != "acme/app" {
		t.Errorf("fork: %+v %v", ev, err)
	}
	// An AGit pull request (git push origin HEAD:refs/for/main/topic) needs no write access, so it
	// counts as a fork's although its head is the base repository.
	agit := strings.Replace(pr("opened", "acme/app"), `"is_draft":true,`, `"is_draft":true,"flow":1,`, 1)
	if ev, err := f.ParseWebhook(signed(agit, "pull_request")); err != nil || ev == nil || ev.Fork != "acme/app" {
		t.Errorf("AGit: %+v %v", ev, err)
	}
	if open, err := f.OpenMergeRequests(forge.Event{Repo: "acme/app", Ref: "feature"}); err != nil || !reflect.DeepEqual(open, []int{3, 5}) {
		t.Fatalf("open merge requests: %v %v", open, err)
	}
}
