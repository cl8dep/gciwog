package store_test

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gciwog/internal/auth"
	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
	"gciwog/internal/store"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "test.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestOpen(t *testing.T) { openStore(t) }

func TestOpenInvalidPath(t *testing.T) {
	// A directory cannot be created under a regular file, even by root, which CI containers run as.
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := store.Open(filepath.Join(file, "db"), nil)
	if err == nil {
		t.Error("expected error for uncreateable path")
	}
}

func testPipeline() *pipeline.Pipeline {
	return &pipeline.Pipeline{
		ID:        1,
		ForgeName: "github",
		Event: forge.Event{
			Repo: "acme/app", Ref: "main", Sha: "abc123",
			DefaultBranch: "main", Title: "Fix it",
			CommitAuthor: "Ana",
		},
		Source:  "push",
		Created: time.Now().Truncate(time.Millisecond),
	}
}

func TestPipeline_InsertAndLoad(t *testing.T) {
	s := openStore(t)
	p := testPipeline()
	if err := s.InsertPipeline(p); err != nil {
		t.Fatal(err)
	}
	got, err := s.Pipeline(p.ID)
	if err != nil || got == nil {
		t.Fatalf("Pipeline: %v %v", got, err)
	}
	if got.Event.Repo != "acme/app" || got.Event.Sha != "abc123" {
		t.Errorf("unexpected pipeline: %+v", got.Event)
	}
}

func TestPipeline_NotFound(t *testing.T) {
	s := openStore(t)
	got, err := s.Pipeline(999)
	if err != nil || got != nil {
		t.Errorf("expected nil, got %v %v", got, err)
	}
}

func TestPipelines_Filter(t *testing.T) {
	s := openStore(t)
	p := testPipeline()
	if err := s.InsertPipeline(p); err != nil {
		t.Fatal(err)
	}
	list, total, err := s.Pipelines(store.PipelineFilter{Repos: []string{"acme/app"}, Page: store.Page{Limit: 10}})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(list) != 1 {
		t.Errorf("want 1, got %d/%d", len(list), total)
	}
	// empty repos list returns none
	list, total, err = s.Pipelines(store.PipelineFilter{Repos: []string{}})
	if err != nil || total != 0 || len(list) != 0 {
		t.Errorf("empty repos: want 0, got %d/%d %v", len(list), total, err)
	}
}

func TestRunner_CRUD(t *testing.T) {
	s := openStore(t)
	r, token, err := s.CreateRunner("test-runner", []string{"docker"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.RunnerByToken(token); err != nil || got == nil || got.ID != r.ID {
		t.Fatalf("RunnerByToken: %v %v", got, err)
	}
	if got, err := s.RunnerByToken("glrt-wrong"); err != nil || got != nil {
		t.Fatalf("RunnerByToken with a wrong token: %v %v", got, err)
	}
	runners, err := s.Runners()
	if err != nil || len(runners) != 1 {
		t.Fatalf("Runners: %v %v", runners, err)
	}

	r.Version = "16.0"
	r.Contacted = time.Now().Truncate(time.Millisecond)
	if err := s.UpdateRunnerContact(r); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteRunner(r.ID); err != nil {
		t.Fatal(err)
	}
	runners, _ = s.Runners()
	if len(runners) != 0 {
		t.Error("runner should be deleted")
	}
	if got, _ := s.RunnerByToken(token); got != nil {
		t.Error("a deleted runner's token should not authenticate")
	}
}

func TestTrace(t *testing.T) {
	s := openStore(t)
	p := testPipeline()
	j := &pipeline.Job{ID: 10, Token: "tok", Name: "build", Stage: "build", When: "on_success", Attempt: 1, Pipeline: p}
	p.Jobs = []*pipeline.Job{j}
	if err := s.InsertPipeline(p); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendTrace(10, 0, []byte("hello ")); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendTrace(10, 6, []byte("world")); err != nil {
		t.Fatal(err)
	}
	data, start, size, err := s.Trace(10, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "hello world" || start != 0 || size != 11 {
		t.Errorf("trace: %q start=%d size=%d", data, start, size)
	}
}

func TestReport(t *testing.T) {
	s := openStore(t)
	p := testPipeline()
	j := &pipeline.Job{ID: 20, Token: "tok2", Name: "test", Stage: "test", When: "on_success", Attempt: 1, Pipeline: p}
	p.Jobs = []*pipeline.Job{j}
	if err := s.InsertPipeline(p); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertReport(20, "junit", map[string]any{"ok": true}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Report(20, "junit")
	if err != nil || got == nil {
		t.Fatalf("Report: %v %v", got, err)
	}
	got2, _ := s.Report(20, "terraform")
	if got2 != nil {
		t.Error("missing report should return nil")
	}
	reports, err := s.PipelineReports(1, "junit")
	if err != nil || len(reports) != 1 {
		t.Errorf("PipelineReports: %v %v", reports, err)
	}
	j.Retried = true
	if err := s.UpdateJob(j); err != nil {
		t.Fatal(err)
	}
	if reports, _ := s.PipelineReports(1, "junit"); len(reports) != 0 {
		t.Errorf("a retried attempt's report must not count: %v", reports)
	}
}

func TestSession(t *testing.T) {
	s := openStore(t)
	ss := auth.Session{
		ID:      "sess1",
		Login:   "ana",
		Name:    "Ana Garcia",
		Repos:   map[string]forge.Access{"acme/app": forge.Write},
		Expires: time.Now().Add(time.Hour).Truncate(time.Millisecond),
	}
	if err := s.CreateSession(ss); err != nil {
		t.Fatal(err)
	}
	got, err := s.Session("sess1")
	if err != nil || got == nil {
		t.Fatalf("Session: %v %v", got, err)
	}
	if got.Login != "ana" || got.Repos["acme/app"] != forge.Write {
		t.Errorf("unexpected session: %+v", got)
	}
	// expired session
	expired := auth.Session{ID: "sess2", Login: "x", Expires: time.Now().Add(-time.Minute)}
	s.CreateSession(expired)
	if got2, _ := s.Session("sess2"); got2 != nil {
		t.Error("expired session should return nil")
	}
}

func TestEnvironment_CRUD(t *testing.T) {
	s := openStore(t)
	e := &store.Environment{Forge: "f", Org: "o", Repo: "r", Name: "staging", Description: "pre-prod"}
	if err := s.CreateEnvironment(e); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateEnvironment(&store.Environment{Forge: "f", Org: "o", Repo: "r", Name: "staging"}); err == nil {
		t.Fatal("duplicate name in the same repo must fail")
	}
	if err := s.UpdateEnvironment(e.ID, "updated"); err != nil {
		t.Fatal(err)
	}
	envs, err := s.ListEnvironments("f", "o", "r")
	if err != nil || len(envs) != 1 || envs[0].Description != "updated" {
		t.Fatalf("got %+v, %v", envs, err)
	}
	if err := s.DeleteEnvironment(e.ID); err != nil {
		t.Fatal(err)
	}
	if envs, _ := s.ListEnvironments("f", "o", "r"); len(envs) != 0 {
		t.Fatalf("expected empty, got %d", len(envs))
	}
}

func TestScopeSecret_BlankUpdateKeepsValueAndWrongKeyFails(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "s.db")
	s, err := store.Open(dbPath, bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	ss := &store.ScopeSecret{Forge: "f", Org: "o", Repo: "r", Key: "TOKEN", Value: "original"}
	if err := s.CreateScopeSecret(ss); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateScopeSecret(ss.ID, "TOKEN", "", "prod"); err != nil {
		t.Fatal(err)
	}
	got, err := s.ScopeSecrets("f", "o", "r", "prod")
	if err != nil || len(got) != 1 || got[0].Value != "original" || got[0].Env != "prod" {
		t.Fatalf("after blank update: %+v, %v", got, err)
	}
	list, _ := s.ListScopeSecrets("f", "o", "r")
	if len(list) != 1 || list[0].Value != "" || list[0].EncryptedValue != nil {
		t.Fatalf("list must not carry secret material: %+v", list)
	}
	s.Close()

	other, err := store.Open(dbPath, bytes.Repeat([]byte{2}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.ScopeSecrets("f", "o", "r", "prod"); err == nil {
		t.Fatal("decrypting with a different key must fail")
	}
	if err := other.CheckSecretKey(); err == nil {
		t.Fatal("startup check must reject a rotated key")
	}
	other.Close()

	none, err := store.Open(dbPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := none.CheckSecretKey(); err == nil {
		t.Fatal("startup check must reject a missing key while secrets are stored")
	}
	none.Close()

	right, err := store.Open(dbPath, bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer right.Close()
	if err := right.CheckSecretKey(); err != nil {
		t.Fatalf("right key: %v", err)
	}
}

func TestCheckSecretKey_EmptyStore(t *testing.T) {
	if err := openStore(t).CheckSecretKey(); err != nil {
		t.Fatalf("no secrets and no key must start: %v", err)
	}
}

// Use case: secrets cannot be written without a key, and reads degrade to "no secrets".
func TestScopeSecrets_WithoutKey(t *testing.T) {
	s := openStore(t)
	if err := s.CreateScopeSecret(&store.ScopeSecret{Forge: "f", Key: "K", Value: "v"}); !errors.Is(err, store.ErrNoSecretKey) {
		t.Errorf("create: %v", err)
	}
	if err := s.UpdateScopeSecret(1, "K", "v", ""); !errors.Is(err, store.ErrNoSecretKey) {
		t.Errorf("update: %v", err)
	}
	if got, err := s.ScopeSecrets("f", "", "", ""); got != nil || err != nil {
		t.Errorf("read: %v %v", got, err)
	}
	if v, err := s.GetScopeSecret(42); v != nil || err != nil {
		t.Errorf("get missing: %v %v", v, err)
	}
	if v, err := s.GetScopeVar(42); v != nil || err != nil {
		t.Errorf("get missing var: %v %v", v, err)
	}
}

// Use case: a corrupted ciphertext is reported, never returned as garbage.
func TestScopeSecrets_CorruptedCiphertext(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "c.db")
	key := bytes.Repeat([]byte{3}, 32)
	s, err := store.Open(dbPath, key)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.CreateScopeSecret(&store.ScopeSecret{Forge: "f", Key: "K", Value: "v"}); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("UPDATE scope_secrets SET encrypted_value = x'01'"); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	if _, err := s.ScopeSecrets("f", "", "", ""); err == nil {
		t.Error("short ciphertext must fail to decrypt")
	}
	if err := s.CheckSecretKey(); err == nil {
		t.Error("startup check must reject a corrupted secret")
	}
}

// Use case: a closed database surfaces errors from every scope, forge and environment call.
func TestScopeStore_ClosedDatabase(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "x.db"), bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	calls := map[string]error{
		"ScopeSecrets":   func() error { _, err := s.ScopeSecrets("f", "", "", ""); return err }(),
		"GetScopeVar":    func() error { _, err := s.GetScopeVar(1); return err }(),
		"GetScopeSecret": func() error { _, err := s.GetScopeSecret(1); return err }(),
		"CheckSecretKey": s.CheckSecretKey(),
		"DeleteEnv":      s.DeleteEnvironment(1),
		"CreateOrg":      s.CreateOrg("f", "o", "O"),
	}
	for name, err := range calls {
		if err == nil {
			t.Errorf("%s: expected an error on a closed database", name)
		}
	}
}

// Use case: an org's display name can be set later without duplicating the org.
func TestCreateOrg_UpdatesDisplayName(t *testing.T) {
	s := openStore(t)
	if err := s.CreateOrg("f", "acme", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateOrg("f", "acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateOrg("f", "acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	orgs, _ := s.ListOrgs("f")
	if len(orgs) != 1 || orgs[0].DisplayName != "Acme" {
		t.Fatalf("orgs: %+v", orgs)
	}
}

// Use case: an admin sets the forge back to inherit. Only the forge's own policy goes: the
// organizations and repositories that set theirs keep them.
func TestForkPolicyRemoveKeepsChildren(t *testing.T) {
	s := openStore(t)
	for _, c := range [][4]string{{"gh", "", "", store.ForkAlways}, {"gh", "acme", "", store.ForkApproval}, {"gh", "acme", "app", store.ForkNever}} {
		if err := s.SetForkPolicy(c[0], c[1], c[2], c[3]); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetForkPolicy("gh", "", "", ""); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][3]string{{"", "", ""}, {"acme", "", store.ForkApproval}, {"acme", "app", store.ForkNever}} {
		if p, err := s.ForkPolicyOf("gh", c[0], c[1]); err != nil || p != c[2] {
			t.Errorf("%s/%s: %q %v, want %q", c[0], c[1], p, err, c[2])
		}
	}
}

// Use case: gciwog restarts. Clouds that trust it kept its public key, so the signing key must stay
// the same, and a different secret_key must not quietly make a new one.
func TestSigningKeySurvivesRestarts(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "ci.db")
	key := bytes.Repeat([]byte{7}, 32)
	open := func(k []byte) *store.Store {
		s, err := store.Open(dsn, k)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open(key)
	first, err := s.SigningKey()
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = open(key)
	again, err := s.SigningKey()
	if err != nil || !again.Equal(first) {
		t.Fatalf("the key changed after a restart: %v", err)
	}
	s.Close()
	s = open(bytes.Repeat([]byte{8}, 32))
	defer s.Close()
	if _, err := s.SigningKey(); err == nil {
		t.Fatal("another secret_key made a new signing key")
	}
}

func TestTouchRunner(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "ci.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, token, err := st.CreateRunner("busy", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Truncate(time.Millisecond)
	if err := st.TouchRunner(r.ID, at); err != nil {
		t.Fatal(err)
	}
	if got, err := st.RunnerByToken(token); err != nil || got == nil || !got.Contacted.Equal(at) {
		t.Errorf("contact: %+v %v, want %v", got, err, at)
	}
}

func TestJobs_ScheduledScope(t *testing.T) {
	s := openStore(t)
	p := testPipeline()
	for _, st := range []string{pipeline.Pending, pipeline.Scheduled, pipeline.Running, pipeline.Success} {
		p.Jobs = append(p.Jobs, &pipeline.Job{ID: int64(len(p.Jobs) + 1), Name: st, State: st, Stage: "test", When: "on_success", Pipeline: p})
	}
	if err := s.InsertPipeline(p); err != nil {
		t.Fatal(err)
	}
	for scope, want := range map[string]int64{"": 4, "pending": 1, "scheduled": 1, "running": 1, "finished": 1} {
		if _, total, err := s.Jobs(store.JobFilter{Scope: scope, Page: store.Page{Limit: 10}}); err != nil || total != want {
			t.Errorf("scope %q: %d jobs, want %d (%v)", scope, total, want, err)
		}
	}
}

func TestCanReadMatchesForgeAndLogin(t *testing.T) {
	s := openStore(t)
	exp := time.Now().Add(time.Hour)
	s.CreateSession(auth.Session{ID: "a", Forge: "github", Login: "ana", Repos: map[string]forge.Access{"acme/other": forge.Read}, Expires: exp})
	s.CreateSession(auth.Session{ID: "b", Forge: "github", Login: "root", Expires: exp})
	s.CreateSession(auth.Session{ID: "c", Forge: "forgejo", Login: "old", Repos: map[string]forge.Access{"acme/other": forge.Read}, Expires: time.Now().Add(-time.Minute)})
	a := auth.New(map[string]forge.Login{"github": nil, "forgejo": nil}, s, []string{"github:root"}, "")
	for _, c := range []struct {
		forge, login string
		want         bool
	}{
		{"github", "ana", true}, {"github", "Ana", true},
		{"forgejo", "ana", false},  // the same name on another forge is another person
		{"github", "bob", false},   // never signed in
		{"github", "root", true},   // admin
		{"forgejo", "root", false}, // an admin elsewhere is not one here
		{"forgejo", "old", false},  // session ended
	} {
		if got := a.CanRead(c.forge, c.login, "acme/other"); got != c.want {
			t.Errorf("%s/%s: %v, want %v", c.forge, c.login, got, c.want)
		}
	}
}
