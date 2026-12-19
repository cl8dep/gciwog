package coordinator

import (
	"cmp"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"gciwog/internal/pipeline"
	"gciwog/internal/store"
)

// gciwog is an OpenID Connect issuer, like GitLab: jobs get ID tokens that clouds (AWS, GCP, Azure)
// and Vault exchange for short-lived credentials, checking them against the keys published here.

const jwksPath = "/oauth/discovery/keys" // GitLab's path

func (s *Server) oidcRoutes(rt gin.IRouter) {
	rt.GET("/.well-known/openid-configuration", func(c *gin.Context) {
		if s.signer == nil {
			c.Status(http.StatusNotFound)
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"issuer":                                s.publicURL,
			"jwks_uri":                              s.publicURL + jwksPath,
			"response_types_supported":              []string{"id_token"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"claims_supported": []string{"iss", "sub", "aud", "exp", "iat", "nbf", "jti", "namespace_path", "project_path",
				"pipeline_id", "pipeline_source", "job_id", "ref", "ref_type", "ref_path", "ref_protected", "sha",
				"environment", "environment_protected", "user_id", "user_login", "runner_id", "runner_environment",
				"ci_config_ref_uri", "ci_config_sha"},
		})
	})
	rt.GET(jwksPath, func(c *gin.Context) {
		if s.signer == nil {
			c.Status(http.StatusNotFound)
			return
		}
		c.JSON(http.StatusOK, gin.H{"keys": []any{s.jwk()}})
	})
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (s *Server) jwk() map[string]string {
	pub := s.signer.PublicKey
	return map[string]string{"kty": "RSA", "alg": "RS256", "use": "sig", "kid": s.kid,
		"n": b64(pub.N.Bytes()), "e": b64(big.NewInt(int64(pub.E)).Bytes())}
}

// thumbprint is the key's RFC 7638 JWK thumbprint, used as its kid.
func thumbprint(pub *rsa.PublicKey) string {
	sum := sha256.Sum256(fmt.Appendf(nil, `{"e":"%s","kty":"RSA","n":"%s"}`, b64(big.NewInt(int64(pub.E)).Bytes()), b64(pub.N.Bytes())))
	return b64(sum[:])
}

func (s *Server) sign(claims map[string]any) (string, error) {
	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": s.kid})
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	unsigned := b64(header) + "." + b64(body)
	sum := sha256.Sum256([]byte(unsigned))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.signer, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return unsigned + "." + b64(sig), nil
}

// fromFork tells whether p or a pipeline upstream of it comes from a fork. Call it with the lock held.
func (s *Server) fromFork(p *pipeline.Pipeline) bool {
	for p.Event.Fork == "" {
		if p.ParentJob == 0 {
			return false
		}
		t := s.jobs[p.ParentJob]
		if t == nil {
			return true // the upstream pipeline is gone, so it cannot be cleared
		}
		p = t.Pipeline
	}
	return true
}

// idTokens are the job's id_tokens as masked variables, with aud expanded with vars, the job's
// variables. A pipeline from a fork gets none, approved or not, and neither does one it triggers:
// its branch names are the fork author's, so a fork branch called main would pass for this
// repository's main in a cloud's trust policy. Call it with the lock held.
func (s *Server) idTokens(j *pipeline.Job, rn *store.Runner, vars []map[string]any) ([]map[string]any, error) {
	if len(j.Spec.IDTokens) == 0 || s.fromFork(j.Pipeline) {
		return nil, nil
	}
	if s.signer == nil {
		return nil, fmt.Errorf("id_tokens need secret_key, to keep the key that signs them")
	}
	p, ev := j.Pipeline, j.Pipeline.Event
	refType, refPath := "branch", "refs/heads/"+ev.Ref
	if ev.Tag {
		refType, refPath = "tag", "refs/tags/"+ev.Ref
	}
	namespace, _, _ := strings.Cut(ev.Repo, "/")
	host := strings.TrimPrefix(strings.TrimPrefix(s.publicURL, "https://"), "http://")
	timeout := j.Spec.Timeout
	if timeout == 0 {
		timeout = 3600
	}
	now := time.Now().Unix()
	base := map[string]any{
		"iss": s.publicURL,
		"sub": "project_path:" + ev.Repo + ":ref_type:" + refType + ":ref:" + ev.Ref,
		"iat": now, "nbf": now - 5, "exp": now + int64(timeout) + 300, // valid for the job's whole timeout
		"namespace_path": namespace, "project_path": ev.Repo,
		"pipeline_id": strconv.FormatInt(p.ID, 10), "pipeline_source": cmp.Or(p.Source, "push"),
		"job_id": strconv.FormatInt(j.ID, 10),
		"ref":    ev.Ref, "ref_type": refType, "ref_path": refPath,
		"ref_protected": "false", // gciwog has no protected branches yet
		"sha":           ev.Sha,
		"runner_id":     rn.ID, "runner_environment": "self-hosted",
		"ci_config_ref_uri": host + "/" + ev.Repo + "//" + ConfigPath + "@" + refPath,
		"ci_config_sha":     ev.Sha,
	}
	// Only a forge account's login can go in a trust policy: a pipeline run from the UI has the
	// person's display name and no ID, and Bitbucket gives display names, which anyone can change.
	if a := ev.Author; a != nil && a.ID != "" {
		base["user_id"] = a.ID
		if p.ForgeName != "bitbucket" {
			base["user_login"] = a.Name
		}
	}
	if j.Spec.Environment != "" {
		base["environment"], base["environment_protected"] = j.Spec.Environment, "false"
	}
	values := map[string]string{}
	for _, v := range vars {
		values[v["key"].(string)] = v["value"].(string)
	}
	var out []map[string]any
	for name, raw := range j.Spec.IDTokens {
		aud := make([]string, len(raw))
		for i, a := range raw {
			if aud[i] = pipeline.Expand(a, values); aud[i] == "" {
				return nil, fmt.Errorf("id_tokens: %s: aud %q is empty once expanded", name, a)
			}
		}
		claims := make(map[string]any, len(base)+2)
		for k, v := range base {
			claims[k] = v
		}
		claims["aud"] = any(aud)
		if len(aud) == 1 {
			claims["aud"] = aud[0]
		}
		jti := make([]byte, 16)
		rand.Read(jti)
		claims["jti"] = hex.EncodeToString(jti)
		tok, err := s.sign(claims)
		if err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"key": name, "value": tok, "public": false, "masked": true})
	}
	return out, nil
}
