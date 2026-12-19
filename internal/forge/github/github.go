// Package github implements forge.Forge as a GitHub App.
package github

import (
	"bytes"
	"cmp"
	"crypto"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"gciwog/internal/forge"
)

// App is a GitHub App: it receives push webhooks, reads files and sets commit statuses
// with short-lived installation tokens.
type App struct {
	appID  string
	key    *rsa.PrivateKey
	secret []byte
	api    string
	web    string // github.com, for the OAuth pages
	http   *http.Client

	clientID, clientSecret string // the App's OAuth client, for signing people in

	mu     sync.Mutex
	tokens map[string]ghToken // installation ID -> token
}

type ghToken struct {
	value string
	exp   time.Time
}

func New(appID, keyPath, secret string) (*App, error) {
	if appID == "" || keyPath == "" || secret == "" {
		return nil, errors.New("GITHUB_APP_ID, GITHUB_APP_KEY and GITHUB_WEBHOOK_SECRET are required")
	}
	raw, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, fmt.Errorf("%s: no PEM block", keyPath)
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		k, err8 := x509.ParsePKCS8PrivateKey(block.Bytes)
		rk, ok := k.(*rsa.PrivateKey)
		if err8 != nil || !ok {
			return nil, fmt.Errorf("%s: not an RSA private key: %w", keyPath, err)
		}
		key = rk
	}
	return &App{
		appID: appID, key: key, secret: []byte(secret),
		api:    "https://api.github.com",
		web:    "https://github.com",
		http:   &http.Client{Timeout: 15 * time.Second},
		tokens: map[string]ghToken{},
	}, nil
}

func (g *App) jwt() (string, error) {
	enc := base64.RawURLEncoding
	now := time.Now().Unix()
	claims, _ := json.Marshal(map[string]any{"iat": now - 60, "exp": now + 540, "iss": g.appID})
	msg := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(msg))
	sig, err := rsa.SignPKCS1v15(nil, g.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return msg + "." + enc.EncodeToString(sig), nil
}

// token returns a cached installation token, renewing it when it has under 5 minutes left.
func (g *App) token(installation string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if t, ok := g.tokens[installation]; ok && time.Until(t.exp) > 5*time.Minute {
		return t.value, nil
	}
	jwt, err := g.jwt()
	if err != nil {
		return "", err
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := g.call("Bearer "+jwt, http.MethodPost, "/app/installations/"+url.PathEscape(installation)+"/access_tokens", nil, &out); err != nil {
		return "", err
	}
	g.tokens[installation] = ghToken{out.Token, out.ExpiresAt}
	return out.Token, nil
}

// call sends an API request. out may be nil, *[]byte for the raw body, or a JSON target.
func (g *App) call(auth, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, g.api+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Accept", "application/vnd.github+json")
	if _, raw := out.(*[]byte); raw {
		req.Header.Set("Accept", "application/vnd.github.raw+json")
	}
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := g.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusNotFound {
		return forge.ErrNotFound
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("github %s %s: %s: %s", method, path, resp.Status, data)
	}
	switch o := out.(type) {
	case nil:
		return nil
	case *[]byte:
		*o = data
		return nil
	default:
		return json.Unmarshal(data, out)
	}
}

func validSignature(secret, body []byte, header string) bool {
	hexSig, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return false
	}
	sig, err := hex.DecodeString(hexSig)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return hmac.Equal(sig, mac.Sum(nil))
}

func (g *App) ParseWebhook(r *http.Request) (*forge.Event, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 25<<20))
	if err != nil {
		return nil, err
	}
	if !validSignature(g.secret, body, r.Header.Get("X-Hub-Signature-256")) {
		return nil, errors.New("invalid signature")
	}
	switch r.Header.Get("X-GitHub-Event") {
	case "push":
	case "pull_request":
		return g.pullRequest(body)
	default:
		return nil, nil
	}
	var p struct {
		Ref        string `json:"ref"`
		After      string `json:"after"`
		Before     string `json:"before"`
		Deleted    bool   `json:"deleted"`
		Repository struct {
			FullName      string `json:"full_name"`
			DefaultBranch string `json:"default_branch"`
		} `json:"repository"`
		Installation struct {
			ID int64 `json:"id"`
		} `json:"installation"`
		Sender     user `json:"sender"`
		HeadCommit struct {
			ID      string `json:"id"`
			Message string `json:"message"`
			URL     string `json:"url"`
			Author  struct {
				Name string `json:"name"`
			} `json:"author"`
		} `json:"head_commit"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, err
	}
	ref, isBranch := strings.CutPrefix(p.Ref, "refs/heads/")
	tag, isTag := strings.CutPrefix(p.Ref, "refs/tags/")
	if !isBranch && !isTag || p.Deleted || p.Installation.ID == 0 {
		return nil, nil
	}
	title, _, _ := strings.Cut(p.HeadCommit.Message, "\n")
	ev := &forge.Event{
		Repo: p.Repository.FullName, Ref: ref, Sha: p.After, Scope: strconv.FormatInt(p.Installation.ID, 10),
		DefaultBranch: p.Repository.DefaultBranch, Before: p.Before,
		Title: title, CommitAuthor: p.HeadCommit.Author.Name, CommitURL: p.HeadCommit.URL, Author: p.Sender.author(),
	}
	if isTag {
		ev.Ref, ev.Tag = tag, true
		// For an annotated tag, after is the tag object; the pipeline runs on the commit it points to.
		if p.HeadCommit.ID != "" && p.HeadCommit.ID != p.After {
			ev.Sha = p.HeadCommit.ID
			if msg, err := g.tagMessage(*ev, p.After); err != nil {
				slog.Error(fmt.Sprintf("github: %s tag %s: %v", ev.Repo, tag, err)) // CI_COMMIT_TAG_MESSAGE stays empty
			} else {
				ev.TagMessage = msg
			}
		}
	}
	return ev, nil
}

func (g *App) tagMessage(ev forge.Event, object string) (string, error) {
	tok, err := g.token(ev.Scope)
	if err != nil {
		return "", err
	}
	var t struct {
		Message string `json:"message"`
	}
	err = g.call("Bearer "+tok, http.MethodGet, "/repos/"+ev.Repo+"/git/tags/"+object, nil, &t)
	// A signed tag's message ends with its signature, which GitLab leaves out of CI_COMMIT_TAG_MESSAGE.
	for _, sig := range []string{"-----BEGIN PGP SIGNATURE-----", "-----BEGIN SSH SIGNATURE-----", "-----BEGIN SIGNED MESSAGE-----"} {
		if i := strings.Index(t.Message, sig); i >= 0 {
			t.Message = t.Message[:i]
		}
	}
	return strings.TrimSpace(t.Message), err
}

// CreateRelease publishes a GitHub release, first creating the tag when it does not exist and has a message.
// Without a message, GitHub creates a lightweight tag itself.
func (g *App) CreateRelease(ev forge.Event, r forge.Release) (string, error) {
	tok, err := g.token(ev.Scope)
	if err != nil {
		return "", err
	}
	auth, repo := "Bearer "+tok, "/repos/"+ev.Repo
	target := cmp.Or(r.Ref, ev.Sha)
	if r.TagMessage != "" {
		err := g.call(auth, http.MethodGet, repo+"/git/ref/tags/"+url.PathEscape(r.TagName), nil, nil)
		if errors.Is(err, forge.ErrNotFound) {
			c, err := g.commit(ev, target)
			if err != nil {
				return "", err
			}
			var obj struct {
				Sha string `json:"sha"`
			}
			if err := g.call(auth, http.MethodPost, repo+"/git/tags", map[string]string{
				"tag": r.TagName, "message": r.TagMessage, "object": c.sha, "type": "commit",
			}, &obj); err != nil {
				return "", err
			}
			if err := g.call(auth, http.MethodPost, repo+"/git/refs", map[string]string{
				"ref": "refs/tags/" + r.TagName, "sha": obj.Sha,
			}, nil); err != nil {
				return "", err
			}
		} else if err != nil {
			return "", err
		}
	}
	body := r.Description
	if len(r.Links) > 0 {
		body += "\n\n**Assets**\n"
		for _, l := range r.Links {
			body += fmt.Sprintf("\n- [%s](%s)", l.Name, l.URL)
		}
	}
	var out struct {
		HTMLURL string `json:"html_url"`
	}
	err = g.call(auth, http.MethodPost, repo+"/releases", map[string]string{
		"tag_name": r.TagName, "target_commitish": target, "name": cmp.Or(r.Name, r.TagName), "body": strings.TrimSpace(body),
	}, &out)
	return out.HTMLURL, err
}

// pullRequest turns an opened, updated or reopened pull request into a merge request event.
func (g *App) pullRequest(body []byte) (*forge.Event, error) {
	type repo struct {
		FullName string `json:"full_name"`
	}
	var p struct {
		Action      string `json:"action"`
		Number      int    `json:"number"`
		PullRequest struct {
			Title   string `json:"title"`
			HTMLURL string `json:"html_url"`
			Draft   bool   `json:"draft"`
			Labels  []struct{ Name string }
			Head    struct {
				Ref  string `json:"ref"`
				Sha  string `json:"sha"`
				Repo *repo  `json:"repo"`
			} `json:"head"`
			Base struct {
				Ref  string `json:"ref"`
				Sha  string `json:"sha"`
				Repo repo   `json:"repo"`
			} `json:"base"`
		} `json:"pull_request"`
		Repository struct {
			DefaultBranch string `json:"default_branch"`
		} `json:"repository"`
		Installation struct {
			ID int64 `json:"id"`
		} `json:"installation"`
		Sender user `json:"sender"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, err
	}
	pr := p.PullRequest
	if p.Action != "opened" && p.Action != "synchronize" && p.Action != "reopened" || p.Installation.ID == 0 {
		return nil, nil
	}
	// The head repository is gone when the fork was deleted: nothing to run.
	if pr.Head.Repo == nil {
		return nil, nil
	}
	mr := &forge.MergeRequest{IID: p.Number, Title: pr.Title, URL: pr.HTMLURL, TargetBranch: pr.Base.Ref, TargetSha: pr.Base.Sha, Draft: pr.Draft}
	for _, l := range pr.Labels {
		mr.Labels = append(mr.Labels, l.Name)
	}
	ev := forge.Event{Repo: pr.Base.Repo.FullName, Ref: pr.Head.Ref, Sha: pr.Head.Sha, Scope: strconv.FormatInt(p.Installation.ID, 10),
		DefaultBranch: p.Repository.DefaultBranch, MergeRequest: mr, Author: p.Sender.author()}
	if pr.Head.Repo.FullName != pr.Base.Repo.FullName {
		ev.Fork = pr.Head.Repo.FullName // its commits are reachable from the base repository as refs/pull/N/head
	}
	// The payload has no commit message; the pipeline shows the head commit like any other.
	if c, err := g.commit(ev, pr.Head.Sha); err == nil {
		ev.Title, ev.CommitAuthor, ev.CommitURL = c.title, c.author, c.url
	} else {
		ev.Title = pr.Title
		slog.Error(fmt.Sprintf("github: %s#%d: %v", ev.Repo, p.Number, err))
	}
	return &ev, nil
}

type commitInfo struct{ sha, title, author, url string }

// user is a GitHub account in a webhook payload.
type user struct {
	ID        int64  `json:"id"`
	Login     string `json:"login"`
	AvatarURL string `json:"avatar_url"`
}

// author is u as a forge.Author. Webhooks give the login, not the display name.
func (u user) author() *forge.Author {
	if u.Login == "" {
		return nil
	}
	return &forge.Author{ID: strconv.FormatInt(u.ID, 10), Login: u.Login, Name: u.Login, Avatar: u.AvatarURL}
}

func (g *App) commit(ev forge.Event, ref string) (commitInfo, error) {
	tok, err := g.token(ev.Scope)
	if err != nil {
		return commitInfo{}, err
	}
	var c struct {
		Sha    string `json:"sha"`
		Commit struct {
			Message string `json:"message"`
			Author  struct {
				Name string `json:"name"`
			} `json:"author"`
		} `json:"commit"`
		HTMLURL string `json:"html_url"`
	}
	if err := g.call("Bearer "+tok, http.MethodGet, "/repos/"+ev.Repo+"/commits/"+url.PathEscape(ref), nil, &c); err != nil {
		return commitInfo{}, err
	}
	title, _, _ := strings.Cut(c.Commit.Message, "\n")
	return commitInfo{c.Sha, title, c.Commit.Author.Name, c.HTMLURL}, nil
}

// OpenMergeRequests lists the open pull requests from ev.Ref of the same repository.
func (g *App) OpenMergeRequests(ev forge.Event) ([]int, error) {
	tok, err := g.token(ev.Scope)
	if err != nil {
		return nil, err
	}
	owner, _, _ := strings.Cut(ev.Repo, "/")
	var prs []struct {
		Number int `json:"number"`
	}
	q := url.Values{"state": {"open"}, "head": {owner + ":" + ev.Ref}, "per_page": {"100"}}
	if err := g.call("Bearer "+tok, http.MethodGet, "/repos/"+ev.Repo+"/pulls?"+q.Encode(), nil, &prs); err != nil {
		return nil, err
	}
	var out []int
	for _, pr := range prs {
		out = append(out, pr.Number)
	}
	return out, nil
}

func (g *App) ReadFile(ev forge.Event, path string) ([]byte, error) {
	tok, err := g.token(ev.Scope)
	if err != nil {
		return nil, err
	}
	var data []byte
	query := ""
	if ev.Sha != "" {
		query = "?ref=" + url.QueryEscape(ev.Sha)
	}
	err = g.call("Bearer "+tok, http.MethodGet, "/repos/"+ev.Repo+"/contents/"+path+query, nil, &data)
	return data, err
}

// ChangedFiles pages through GitHub's compare API, which lists at most 3000 files.
func (g *App) ChangedFiles(ev forge.Event, base string) ([]string, error) {
	tok, err := g.token(ev.Scope)
	if err != nil {
		return nil, err
	}
	var files []string
	for page := 1; ; page++ {
		var out struct {
			Files []struct {
				Filename         string `json:"filename"`
				PreviousFilename string `json:"previous_filename"`
			} `json:"files"`
		}
		path := fmt.Sprintf("/repos/%s/compare/%s...%s?per_page=100&page=%d", ev.Repo, url.PathEscape(base), url.PathEscape(ev.Sha), page)
		if err := g.call("Bearer "+tok, http.MethodGet, path, nil, &out); err != nil {
			return nil, err
		}
		for _, f := range out.Files {
			files = append(files, f.Filename)
			if f.PreviousFilename != "" {
				files = append(files, f.PreviousFilename) // a rename changes both paths
			}
		}
		if len(out.Files) < 100 {
			return files, nil
		}
		if page == 30 {
			return nil, errors.New("more than 3000 changed files")
		}
	}
}

func (g *App) Resolve(ev forge.Event) (forge.Event, error) {
	tok, err := g.token(ev.Scope)
	if err != nil {
		return ev, err
	}
	var repo struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := g.call("Bearer "+tok, http.MethodGet, "/repos/"+ev.Repo, nil, &repo); err != nil {
		return ev, err
	}
	ev.DefaultBranch = repo.DefaultBranch
	if ev.Ref == "" {
		ev.Ref = repo.DefaultBranch
	}
	c, err := g.commit(ev, ev.Ref)
	if err != nil {
		return ev, err
	}
	ev.Sha, ev.Title, ev.CommitAuthor, ev.CommitURL = c.sha, c.title, c.author, c.url
	return ev, nil
}

func (g *App) ListFiles(ev forge.Event) ([]string, error) {
	tok, err := g.token(ev.Scope)
	if err != nil {
		return nil, err
	}
	var out struct {
		Truncated bool `json:"truncated"`
		Tree      []struct {
			Path string `json:"path"`
			Type string `json:"type"`
		} `json:"tree"`
	}
	if err := g.call("Bearer "+tok, http.MethodGet, "/repos/"+ev.Repo+"/git/trees/"+url.PathEscape(ev.Sha)+"?recursive=1", nil, &out); err != nil {
		return nil, err
	}
	if out.Truncated {
		return nil, errors.New("the repo has too many files for GitHub to list at once")
	}
	var files []string
	for _, e := range out.Tree {
		if e.Type == "blob" {
			files = append(files, e.Path)
		}
	}
	return files, nil
}

// CloneURL embeds an installation token, which GitHub expires after one hour.
func (g *App) CloneURL(ev forge.Event) (string, error) {
	tok, err := g.token(ev.Scope)
	if err != nil {
		return "", err
	}
	return "https://x-access-token:" + tok + "@github.com/" + ev.Repo + ".git", nil
}

func (g *App) SetStatus(ev forge.Event, st forge.Status) error {
	tok, err := g.token(ev.Scope)
	if err != nil {
		return err
	}
	// A skipped job is not a failure (an on_failure job that was not needed is skipped too);
	// GitHub counts error as failed, so it goes out as success with its description.
	state := map[string]string{
		"pending": "pending", "running": "pending", "success": "success",
		"failed": "failure", "skipped": "success", "canceling": "pending", "canceled": "error",
	}[st.State]
	desc := st.Description
	if len(desc) > 140 {
		desc = desc[:137] + "..."
	}
	return g.call("Bearer "+tok, http.MethodPost, "/repos/"+ev.Repo+"/statuses/"+ev.Sha, map[string]string{
		"state": state, "context": st.Context, "description": desc, "target_url": st.TargetURL,
	}, nil)
}

// EnableLogin lets people sign in with the App's OAuth client (user-to-server tokens).
func (g *App) EnableLogin(clientID, clientSecret string) {
	g.clientID, g.clientSecret = clientID, clientSecret
}

func (g *App) AuthURL(state, redirect string) string {
	return g.web + "/login/oauth/authorize?" + url.Values{"client_id": {g.clientID}, "redirect_uri": {redirect}, "state": {state}}.Encode()
}

// Login trades the code for a user token, reads who signed in and which repositories of the App's
// installations they can see, then drops the token.
func (g *App) Login(code, redirect string) (forge.User, error) {
	var u forge.User
	form := url.Values{"client_id": {g.clientID}, "client_secret": {g.clientSecret}, "code": {code}, "redirect_uri": {redirect}}
	req, err := http.NewRequest(http.MethodPost, g.web+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return u, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := g.http.Do(req)
	if err != nil {
		return u, err
	}
	defer resp.Body.Close()
	var tok struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tok); err != nil {
		return u, fmt.Errorf("github token: %s: %w", resp.Status, err)
	}
	if tok.AccessToken == "" {
		return u, fmt.Errorf("github token: %s %s", tok.Error, tok.Description)
	}
	auth := "Bearer " + tok.AccessToken

	var me struct{ Login, Name string }
	if err := g.call(auth, http.MethodGet, "/user", nil, &me); err != nil {
		return u, err
	}
	u.Login, u.Name, u.Repos = me.Login, me.Name, map[string]forge.Access{}
	if u.Name == "" {
		u.Name = me.Login
	}
	var installs []int64
	for page := 1; ; page++ {
		var out struct {
			Installations []struct{ ID int64 } `json:"installations"`
		}
		if err := g.call(auth, http.MethodGet, fmt.Sprintf("/user/installations?per_page=100&page=%d", page), nil, &out); err != nil {
			return u, err
		}
		for _, in := range out.Installations {
			installs = append(installs, in.ID)
		}
		if len(out.Installations) < 100 {
			break
		}
	}
	for _, id := range installs {
		for page := 1; ; page++ {
			var out struct {
				Repositories []struct {
					FullName    string `json:"full_name"`
					Permissions struct {
						Pull, Push bool
					} `json:"permissions"`
				} `json:"repositories"`
			}
			if err := g.call(auth, http.MethodGet, fmt.Sprintf("/user/installations/%d/repositories?per_page=100&page=%d", id, page), nil, &out); err != nil {
				return u, err
			}
			for _, rp := range out.Repositories {
				switch {
				case rp.Permissions.Push:
					u.Repos[rp.FullName] = forge.Write
				case rp.Permissions.Pull:
					u.Repos[rp.FullName] = forge.Read
				}
			}
			if len(out.Repositories) < 100 {
				break
			}
		}
	}
	// Revoke the user token — it was needed only to list repos above.
	if err := g.revokeToken(tok.AccessToken); err != nil {
		slog.Error(fmt.Sprintf("github: revoking user token: %v", err))
	}
	return u, nil
}

// revokeToken calls the GitHub App token-revocation endpoint using Basic auth.
// Failure is non-fatal; the caller logs it.
func (g *App) revokeToken(token string) error {
	body, _ := json.Marshal(map[string]string{"access_token": token})
	req, err := http.NewRequest(http.MethodDelete, g.api+"/applications/"+g.clientID+"/token", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.SetBasicAuth(g.clientID, g.clientSecret)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := g.http.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("status %s", resp.Status)
	}
	return nil
}

var (
	_ forge.Forge = (*App)(nil)
	_ forge.Login = (*App)(nil)
)
