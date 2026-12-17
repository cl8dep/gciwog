package bitbucket

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"gciwog/internal/forge"
)

func newTestForge(t *testing.T) *Forge {
	t.Helper()
	f, err := New("", "tok", "s3cret")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func sig(body string) string {
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func post(body, eventKey string) *http.Request {
	r := httptest.NewRequest("POST", "/hooks/bitbucket", strings.NewReader(body))
	r.Header.Set("X-Hub-Signature", sig(body))
	r.Header.Set("X-Event-Key", eventKey)
	return r
}

func TestNew(t *testing.T) {
	if _, err := New("", "", "s3cret"); err == nil {
		t.Error("empty token should error")
	}
	if _, err := New("", "tok", ""); err == nil {
		t.Error("empty secret should error")
	}
	if _, err := New("", "tok", "s3cret"); err != nil {
		t.Error(err)
	}
}

func TestParseAuthorName(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"Ana Garcia <ana@example.com>", "Ana Garcia"},
		{"bot", "bot"},
		{"", ""},
	} {
		if got := parseAuthorName(tc.raw); got != tc.want {
			t.Errorf("parseAuthorName(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestParseWebhook_BadSig(t *testing.T) {
	f := newTestForge(t)
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{}`))
	r.Header.Set("X-Hub-Signature", "sha256=00")
	r.Header.Set("X-Event-Key", "repo:push")
	if _, err := f.ParseWebhook(r); err == nil {
		t.Error("bad signature should error")
	}
}

func TestParseWebhook_UnknownEvent(t *testing.T) {
	f := newTestForge(t)
	ev, err := f.ParseWebhook(post(`{}`, "repo:fork"))
	if err != nil || ev != nil {
		t.Errorf("unknown event: got %v %v", ev, err)
	}
}

const pushPayload = `{
  "push": {"changes": [{"new": {"type": "branch", "name": "main", "target": {
    "hash": "abc123",
    "message": "Fix bug\n\nbody",
    "author": {"raw": "Ana Garcia <ana@example.com>"},
    "links": {"html": {"href": "https://bitbucket.org/acme/app/commits/abc123"}}
  }}, "old": {"target": {"hash": "prev"}}, "closed": false}]},
  "repository": {"full_name": "acme/app", "mainbranch": {"name": "main"}},
  "actor": {"account_id": "u1", "display_name": "Ana", "links": {"avatar": {"href": "https://av/ana"}}}
}`

func TestParseWebhook_Push(t *testing.T) {
	f := newTestForge(t)
	ev, err := f.ParseWebhook(post(pushPayload, "repo:push"))
	if err != nil {
		t.Fatal(err)
	}
	want := &forge.Event{
		Repo: "acme/app", Ref: "main", Sha: "abc123", Before: "prev",
		DefaultBranch: "main", Title: "Fix bug",
		CommitAuthor: "Ana Garcia",
		CommitURL:    "https://bitbucket.org/acme/app/commits/abc123",
		Author:       &forge.Author{ID: "u1", Name: "Ana", Avatar: "https://av/ana"},
	}
	if !reflect.DeepEqual(ev, want) {
		t.Errorf("push:\ngot  %+v\nwant %+v", ev, want)
	}
}

func TestParseWebhook_Tag(t *testing.T) {
	f := newTestForge(t)
	body := strings.Replace(pushPayload, `"type": "branch"`, `"type": "tag"`, 1)
	ev, err := f.ParseWebhook(post(body, "repo:push"))
	if err != nil {
		t.Fatal(err)
	}
	if ev == nil || !ev.Tag {
		t.Error("tag push should set Tag=true")
	}
}

func TestParseWebhook_PushClosed(t *testing.T) {
	f := newTestForge(t)
	body := strings.Replace(pushPayload, `"closed": false`, `"closed": true`, 1)
	ev, err := f.ParseWebhook(post(body, "repo:push"))
	if err != nil || ev != nil {
		t.Errorf("closed push should return nil, got %v %v", ev, err)
	}
}

const prPayload = `{
  "pullrequest": {
    "id": 42, "title": "My PR",
    "links": {"html": {"href": "https://bitbucket.org/acme/app/pull-requests/42"}},
    "source": {
      "branch": {"name": "feat"}, "commit": {"hash": "feasha"},
      "repository": {"full_name": "acme/app"}
    },
    "destination": {"branch": {"name": "main"}, "commit": {"hash": "mainsha"}}
  },
  "repository": {"full_name": "acme/app", "mainbranch": {"name": "main"}},
  "actor": {"account_id": "u2", "display_name": "Bob", "links": {"avatar": {"href": ""}}}
}`

func TestParseWebhook_PR(t *testing.T) {
	f := newTestForge(t)
	for _, key := range []string{"pullrequest:created", "pullrequest:updated"} {
		ev, err := f.ParseWebhook(post(prPayload, key))
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		if ev == nil || ev.MergeRequest == nil {
			t.Fatalf("%s: nil event or MR", key)
		}
		if ev.MergeRequest.IID != 42 || ev.Ref != "feat" || ev.Sha != "feasha" {
			t.Errorf("%s: unexpected event %+v", key, ev)
		}
	}
}

func TestParseWebhook_PRFromFork(t *testing.T) {
	f := newTestForge(t)
	// replace only the source repo full_name to simulate a fork
	body := strings.Replace(prPayload,
		`"repository": {"full_name": "acme/app"}`,
		`"repository": {"full_name": "fork/app"}`, 1)
	ev, err := f.ParseWebhook(post(body, "pullrequest:created"))
	if err != nil || ev != nil {
		t.Errorf("fork PR should return nil, got %v %v", ev, err)
	}
}
