package coordinator_test

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
	"gciwog/internal/store"
)

const idTokensConfig = `default:
  id_tokens:
    GCP_TOKEN: {aud: "https://iam.googleapis.com/projects/$GCP_PROJECT_NUMBER/locations/global/workloadIdentityPools/ci/providers/gciwog"}
deploy:
  environment: production
  id_tokens:
    AWS_TOKEN: {aud: [sts.amazonaws.com, other]}
  script: [x]
plan:
  script: [x]
`

// verify checks a token the way a cloud does: with the key the discovery document points to.
func verify(t *testing.T, base, token string) map[string]any {
	t.Helper()
	var disc struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	getJSON(t, base+"/.well-known/openid-configuration", &disc)
	if disc.Issuer != "http://ci" || disc.JWKSURI != "http://ci/oauth/discovery/keys" {
		t.Fatalf("discovery: %+v", disc)
	}
	var jwks struct {
		Keys []struct{ Kid, N, E, Kty, Alg string } `json:"keys"`
	}
	getJSON(t, base+"/oauth/discovery/keys", &jwks)
	parts := strings.Split(token, ".")
	if len(parts) != 3 || len(jwks.Keys) != 1 {
		t.Fatalf("token has %d parts, JWKS %d keys", len(parts), len(jwks.Keys))
	}
	var header struct{ Alg, Kid string }
	decodePart(t, parts[0], &header)
	k := jwks.Keys[0]
	if header.Alg != "RS256" || header.Kid != k.Kid || k.Kty != "RSA" {
		t.Fatalf("header %+v, key %+v", header, k)
	}
	n, _ := base64.RawURLEncoding.DecodeString(k.N)
	e, _ := base64.RawURLEncoding.DecodeString(k.E)
	pub := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig); err != nil {
		t.Fatalf("signature: %v", err)
	}
	var claims map[string]any
	decodePart(t, parts[1], &claims)
	return claims
}

func decodePart(t *testing.T, part string, out any) {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatal(err)
	}
}

// Use case: a deploy job exchanges its ID tokens for AWS and GCP credentials (workload identity
// federation), so no cloud key is stored in gciwog.
func TestIDTokens(t *testing.T) {
	f := &fakeForge{config: idTokensConfig, event: &forge.Event{Repo: "acme/app", Ref: "main", Sha: "abc123",
		Author: &forge.Author{ID: "42", Name: "ana"}}}
	srv, ts, st, _ := newKeyedServer(t, f)
	// An admin's variable, which the pipeline file cannot see when it is parsed.
	if err := st.CreateScopeVar(&store.ScopeVar{Forge: "fake", Key: "GCP_PROJECT_NUMBER", Value: "123"}); err != nil {
		t.Fatal(err)
	}
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	byName := map[string]map[string]payloadVar{}
	for range 2 {
		j := r.take()
		if j == nil {
			t.Fatal("no job")
		}
		byName[j.JobInfo.Name] = payloadVars(j)
	}
	vars, plan := byName["deploy"], byName["plan"]
	// A job's id_tokens replace default's, as GitLab does with every default keyword.
	if v := vars["AWS_TOKEN"]; len(v.values) != 1 || !v.masked || len(vars["GCP_TOKEN"].values) != 0 {
		t.Fatalf("deploy: AWS %+v, GCP %+v", v, vars["GCP_TOKEN"])
	}
	if v := plan["GCP_TOKEN"]; len(v.values) != 1 || !v.masked {
		t.Fatalf("plan: %+v", v)
	}

	c := verify(t, ts.URL, vars["AWS_TOKEN"].values[0])
	for k, want := range map[string]any{
		"iss": "http://ci", "sub": "project_path:acme/app:ref_type:branch:ref:main",
		"project_path": "acme/app", "namespace_path": "acme", "ref": "main", "ref_type": "branch", "ref_path": "refs/heads/main",
		"ref_protected": "false", "sha": "abc123", "pipeline_id": "1", "pipeline_source": "push",
		"user_login": "ana", "user_id": "42", "environment": "production", "runner_environment": "self-hosted",
		"ci_config_ref_uri": "ci/acme/app//.gitlab-ci.yml@refs/heads/main",
	} {
		if c[k] != want {
			t.Errorf("claim %s: %v, want %v", k, c[k], want)
		}
	}
	if aud, _ := c["aud"].([]any); len(aud) != 2 || aud[0] != "sts.amazonaws.com" {
		t.Errorf("aud: %v", c["aud"])
	}
	now := float64(time.Now().Unix())
	if exp, _ := c["exp"].(float64); exp < now+3600 || exp > now+3600+600 {
		t.Errorf("exp %v: should last the job's timeout", c["exp"])
	}
	if g := verify(t, ts.URL, plan["GCP_TOKEN"].values[0]); !strings.HasPrefix(g["aud"].(string), "https://iam.googleapis.com/projects/123/") || g["jti"] == c["jti"] {
		t.Errorf("the default token: aud %v, jti %v", g["aud"], g["jti"])
	}
}

// Use case: an approved pull request from a fork whose branch is called main. It gets no token,
// or it would pass for the repository's main in a cloud's trust policy.
func TestIDTokensNotForForks(t *testing.T) {
	cfg := "deploy: {id_tokens: {AWS_TOKEN: {aud: sts.amazonaws.com}}, script: [x], rules: [{when: always}]}\n"
	f := &fakeForge{config: cfg, event: &forge.Event{Repo: "acme/app", Ref: "main", Sha: "f0f0f0", Fork: "mallory/app",
		MergeRequest: &forge.MergeRequest{IID: 7, TargetBranch: "main"}}}
	srv, ts, st, _ := newKeyedServer(t, f)
	st.SetForkPolicy("fake", "", "", "approval")
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	pipelineStatus(t, srv, 1)
	if err := srv.Approve(1); err != nil {
		t.Fatal(err)
	}
	j := r.take()
	if j == nil {
		t.Fatal("no job")
	}
	if v := payloadVars(j); len(v["AWS_TOKEN"].values)+len(v["GCP_TOKEN"].values) != 0 {
		t.Error("a fork's job got ID tokens")
	}
}

// Use case: id_tokens without secret_key. The job fails and says why, instead of running without them.
func TestIDTokensNeedSecretKey(t *testing.T) {
	f := &fakeForge{config: idTokensConfig}
	srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	if j := r.take(); j != nil {
		t.Fatal("the job ran without its ID tokens")
	}
	var state, trace string
	srv.Read(func(_ []*pipeline.Pipeline, jobs map[int64]*pipeline.Job) {
		state, trace = jobs[1].State, string(jobs[1].Trace)
	})
	if state != pipeline.Failed || !strings.Contains(trace, "secret_key") {
		t.Errorf("job: %s %q", state, trace)
	}
	resp, err := http.Get(ts.URL + "/.well-known/openid-configuration")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("discovery without a key: %s", resp.Status)
	}
}

// Use case: an approved fork pull request triggers a pipeline on this repository's main. That
// pipeline runs what the fork asked for, so it gets no token either.
func TestIDTokensNotDownstreamOfForks(t *testing.T) {
	cfg := "bump: {trigger: {project: acme/deployer, branch: main}, rules: [{when: always}]}\n"
	f := &fakeForge{config: cfg, event: &forge.Event{Repo: "acme/app", Ref: "main", Sha: "f0f0f0", Fork: "mallory/app",
		MergeRequest: &forge.MergeRequest{IID: 7, TargetBranch: "main"}},
		files: map[string]string{"acme/deployer:.gitlab-ci.yml": "deploy: {id_tokens: {AWS_TOKEN: {aud: sts.amazonaws.com}}, script: [x]}\n"}}
	srv, ts, st, _ := newKeyedServer(t, f)
	st.SetForkPolicy("fake", "", "", "approval")
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	pipelineStatus(t, srv, 1)
	if err := srv.Approve(1); err != nil {
		t.Fatal(err)
	}
	waitReady(t, srv, 2) // the trigger job makes the downstream pipeline in the background
	j := r.take()
	if j == nil || j.JobInfo.Name != "deploy" {
		t.Fatalf("downstream job: %+v", j)
	}
	if len(payloadVars(j)["AWS_TOKEN"].values) != 0 {
		t.Error("a pipeline triggered by a fork got ID tokens")
	}
}

// Use case: a trust policy keyed on user_login. A display name, as a pipeline run from the UI
// carries, can be changed by its owner, so it does not become user_login.
func TestIDTokensUserLoginNeedsAnAccount(t *testing.T) {
	cfg := "deploy: {id_tokens: {T: {aud: x}}, script: [x]}\n"
	f := &fakeForge{config: cfg, event: &forge.Event{Repo: "acme/app", Ref: "main", Sha: "abc", Author: &forge.Author{Name: "release-bot"}}}
	srv, ts, _, _ := newKeyedServer(t, f)
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	j := r.take()
	if j == nil {
		t.Fatal("no job")
	}
	c := verify(t, ts.URL, payloadVars(j)["T"].values[0])
	if _, ok := c["user_login"]; ok {
		t.Errorf("user_login from a display name: %v", c["user_login"])
	}
	if _, ok := c["user_id"]; ok {
		t.Errorf("user_id without an account: %v", c["user_id"])
	}
}

// Use case: aud names a variable nobody set. The job fails and says so, instead of getting a token
// no cloud accepts.
func TestIDTokensEmptyAudience(t *testing.T) {
	f := &fakeForge{config: "deploy: {id_tokens: {T: {aud: $UNSET}}, script: [x]}\n"}
	srv, ts, _, _ := newKeyedServer(t, f)
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	if j := r.take(); j != nil {
		t.Fatal("the job ran with an empty aud")
	}
	var state, trace string
	srv.Read(func(_ []*pipeline.Pipeline, jobs map[int64]*pipeline.Job) {
		state, trace = jobs[1].State, string(jobs[1].Trace)
	})
	if state != pipeline.Failed || !strings.Contains(trace, "aud") {
		t.Errorf("job: %s %q", state, trace)
	}
}
