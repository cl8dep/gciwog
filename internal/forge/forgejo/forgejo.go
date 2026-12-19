// Package forgejo implements forge.Forge for Forgejo (and compatible Gitea/Gogs) instances.
package forgejo

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"gciwog/internal/forge"
)

// Forge talks to a Forgejo, Gitea, or Gogs instance as a bot account.
type Forge struct {
	name      string // "forgejo" or "gogs", used in log messages
	sigHeader string // webhook HMAC signature header
	evtHeader string // webhook event-type header
	base      string // https://codeberg.org, no trailing slash
	secret    []byte // webhook HMAC secret
	token     string // bot account personal access token
	http      *http.Client

	clientID, clientSecret string // OAuth2 app for sign-in
}

func New(baseURL, webhookSecret, botToken string) (*Forge, error) {
	return newWith("forgejo", "X-Gitea-Signature", "X-Gitea-Event", baseURL, webhookSecret, botToken)
}

// NewGogs creates a Forge configured for Gogs, which uses X-Gogs-* webhook headers
// but otherwise shares the same /api/v1/ REST API as Forgejo.
func NewGogs(baseURL, webhookSecret, botToken string) (*Forge, error) {
	return newWith("gogs", "X-Gogs-Signature", "X-Gogs-Event", baseURL, webhookSecret, botToken)
}

func newWith(name, sigHeader, evtHeader, baseURL, webhookSecret, botToken string) (*Forge, error) {
	prefix := strings.ToUpper(name)
	if baseURL == "" || webhookSecret == "" || botToken == "" {
		return nil, fmt.Errorf("%s_URL, %s_WEBHOOK_SECRET and %s_TOKEN are required", prefix, prefix, prefix)
	}
	return &Forge{
		name: name, sigHeader: sigHeader, evtHeader: evtHeader,
		base:   strings.TrimSuffix(baseURL, "/"),
		secret: []byte(webhookSecret),
		token:  botToken,
		http:   &http.Client{Timeout: 15 * time.Second},
	}, nil
}

// call sends a Forgejo API request. out may be nil or a JSON target.
func (f *Forge) call(auth, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, f.base+"/api/v1"+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := f.http.Do(req)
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
		return fmt.Errorf("%s %s %s: %s: %s", f.name, method, path, resp.Status, data)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

func (f *Forge) auth() string { return "token " + f.token }

func validSignature(secret, body []byte, header string) bool {
	sig, err := hex.DecodeString(header)
	if err != nil || len(sig) == 0 {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return hmac.Equal(sig, mac.Sum(nil))
}

type gjUser struct {
	ID        int64  `json:"id"`
	Login     string `json:"login"`
	AvatarURL string `json:"avatar_url"`
}

func (u gjUser) author() *forge.Author {
	if u.Login == "" {
		return nil
	}
	return &forge.Author{ID: fmt.Sprintf("%d", u.ID), Login: u.Login, Name: u.Login, Avatar: u.AvatarURL}
}

func (f *Forge) ParseWebhook(r *http.Request) (*forge.Event, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 25<<20))
	if err != nil {
		return nil, err
	}
	if !validSignature(f.secret, body, r.Header.Get(f.sigHeader)) {
		return nil, errors.New("invalid signature")
	}
	switch r.Header.Get(f.evtHeader) {
	case "push":
	case "pull_request":
		return f.pullRequest(body)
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
		Pusher     gjUser `json:"pusher"`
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
	if (!isBranch && !isTag) || p.Deleted {
		return nil, nil
	}
	title, _, _ := strings.Cut(p.HeadCommit.Message, "\n")
	ev := &forge.Event{
		Repo: p.Repository.FullName, Ref: ref, Sha: p.After, Before: p.Before,
		DefaultBranch: p.Repository.DefaultBranch,
		Title:         title, CommitAuthor: p.HeadCommit.Author.Name, CommitURL: p.HeadCommit.URL,
		Author: p.Pusher.author(),
	}
	if isTag {
		ev.Ref, ev.Tag = tag, true
		// For an annotated tag, after is the tag object; head_commit.id is the actual commit.
		if p.HeadCommit.ID != "" && p.HeadCommit.ID != p.After {
			ev.Sha = p.HeadCommit.ID
			if msg, err := f.tagMessage(*ev, p.After); err != nil {
				slog.Error(fmt.Sprintf("%s: %s tag %s: %v", f.name, ev.Repo, tag, err))
			} else {
				ev.TagMessage = msg
			}
		}
	}
	return ev, nil
}

func (f *Forge) tagMessage(ev forge.Event, object string) (string, error) {
	var t struct {
		Message string `json:"message"`
	}
	err := f.call(f.auth(), http.MethodGet, "/repos/"+ev.Repo+"/git/tags/"+object, nil, &t)
	return strings.TrimSpace(t.Message), err
}

func (f *Forge) pullRequest(body []byte) (*forge.Event, error) {
	type repo struct {
		FullName string `json:"full_name"`
	}
	var p struct {
		Action      string `json:"action"`
		Number      int    `json:"number"`
		PullRequest struct {
			Title   string `json:"title"`
			HTMLURL string `json:"html_url"`
			Draft   bool   `json:"is_draft"`
			Flow    int    `json:"flow"` // 1 for AGit: pushed to refs/for/<branch>, by anyone who can read the repository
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
		Sender gjUser `json:"sender"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, err
	}
	pr := p.PullRequest
	if p.Action != "opened" && p.Action != "synchronized" && p.Action != "reopened" {
		return nil, nil
	}
	if pr.Head.Repo == nil {
		return nil, nil
	}
	mr := &forge.MergeRequest{
		IID: p.Number, Title: pr.Title, URL: pr.HTMLURL,
		TargetBranch: pr.Base.Ref, TargetSha: pr.Base.Sha, Draft: pr.Draft,
	}
	for _, l := range pr.Labels {
		mr.Labels = append(mr.Labels, l.Name)
	}
	ev := &forge.Event{
		Repo: pr.Base.Repo.FullName, Ref: pr.Head.Ref, Sha: pr.Head.Sha,
		DefaultBranch: p.Repository.DefaultBranch, MergeRequest: mr, Author: p.Sender.author(),
	}
	// An AGit pull request names the base repository as its head, but its author may only have read
	// access, so it is handled like a fork's.
	if pr.Head.Repo.FullName != pr.Base.Repo.FullName || pr.Flow == 1 {
		ev.Fork = pr.Head.Repo.FullName // its commits are reachable from the base repository as refs/pull/N/head
	}
	if c, err := f.commitInfo(*ev, pr.Head.Sha); err == nil {
		ev.Title, ev.CommitAuthor, ev.CommitURL = c.title, c.author, c.url
	} else {
		ev.Title = pr.Title
		slog.Error(fmt.Sprintf("%s: %s#%d: %v", f.name, ev.Repo, p.Number, err))
	}
	return ev, nil
}

type commitInfo struct{ sha, title, author, url string }

func (f *Forge) commitInfo(ev forge.Event, ref string) (commitInfo, error) {
	var c struct {
		SHA     string `json:"sha"`
		HTMLURL string `json:"html_url"`
		Commit  struct {
			Message string `json:"message"`
			Author  struct {
				Name string `json:"name"`
			} `json:"author"`
		} `json:"commit"`
	}
	// Forgejo and Gitea serve one commit, by SHA or ref, under /git/commits; Gogs under /commits.
	path := "/git/commits/"
	if f.name == "gogs" {
		path = "/commits/"
	}
	if err := f.call(f.auth(), http.MethodGet, "/repos/"+ev.Repo+path+url.PathEscape(ref), nil, &c); err != nil {
		return commitInfo{}, err
	}
	title, _, _ := strings.Cut(c.Commit.Message, "\n")
	return commitInfo{c.SHA, title, c.Commit.Author.Name, c.HTMLURL}, nil
}

func (f *Forge) ReadFile(ev forge.Event, path string) ([]byte, error) {
	var out struct {
		Content string `json:"content"`
	}
	query := ""
	if ev.Sha != "" {
		query = "?ref=" + url.QueryEscape(ev.Sha)
	}
	if err := f.call(f.auth(), http.MethodGet, "/repos/"+ev.Repo+"/contents/"+path+query, nil, &out); err != nil {
		return nil, err
	}
	// Forgejo wraps file content as base64 with embedded newlines.
	return base64.StdEncoding.DecodeString(strings.ReplaceAll(out.Content, "\n", ""))
}

func (f *Forge) ChangedFiles(ev forge.Event, base string) ([]string, error) {
	var out struct {
		Diffs struct {
			Files []struct {
				Name    string `json:"name"`
				OldName string `json:"old_name"`
			} `json:"files"`
			IsIncomplete bool `json:"is_incomplete"`
		} `json:"diffs"`
	}
	path := "/repos/" + ev.Repo + "/compare/" + url.PathEscape(base) + "..." + url.PathEscape(ev.Sha)
	if err := f.call(f.auth(), http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	if out.Diffs.IsIncomplete {
		return nil, fmt.Errorf("too many changed files for %s to compare at once", f.name)
	}
	var files []string
	for _, file := range out.Diffs.Files {
		files = append(files, file.Name)
		if file.OldName != "" && file.OldName != file.Name {
			files = append(files, file.OldName) // a rename changes both paths
		}
	}
	return files, nil
}

func (f *Forge) Resolve(ev forge.Event) (forge.Event, error) {
	var repo struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := f.call(f.auth(), http.MethodGet, "/repos/"+ev.Repo, nil, &repo); err != nil {
		return ev, err
	}
	ev.DefaultBranch = repo.DefaultBranch
	if ev.Ref == "" {
		ev.Ref = repo.DefaultBranch
	}
	c, err := f.commitInfo(ev, ev.Ref)
	if err != nil {
		return ev, err
	}
	ev.Sha, ev.Title, ev.CommitAuthor, ev.CommitURL = c.sha, c.title, c.author, c.url
	return ev, nil
}

func (f *Forge) ListFiles(ev forge.Event) ([]string, error) {
	var out struct {
		Truncated bool `json:"truncated"`
		Tree      []struct {
			Path string `json:"path"`
			Type string `json:"type"`
		} `json:"tree"`
	}
	if err := f.call(f.auth(), http.MethodGet, "/repos/"+ev.Repo+"/git/trees/"+url.PathEscape(ev.Sha)+"?recursive=true", nil, &out); err != nil {
		return nil, err
	}
	if out.Truncated {
		return nil, fmt.Errorf("the repo has too many files for %s to list at once", f.name)
	}
	var files []string
	for _, e := range out.Tree {
		if e.Type == "blob" {
			files = append(files, e.Path)
		}
	}
	return files, nil
}

func (f *Forge) OpenMergeRequests(ev forge.Event) ([]int, error) {
	owner, _, _ := strings.Cut(ev.Repo, "/")
	var prs []struct {
		Number int `json:"number"`
	}
	q := url.Values{"state": {"open"}, "head": {owner + ":" + ev.Ref}, "limit": {"50"}}
	if err := f.call(f.auth(), http.MethodGet, "/repos/"+ev.Repo+"/pulls?"+q.Encode(), nil, &prs); err != nil {
		return nil, err
	}
	var out []int
	for _, pr := range prs {
		out = append(out, pr.Number)
	}
	return out, nil
}

func (f *Forge) CloneURL(ev forge.Event) (string, error) {
	u, err := url.Parse(f.base)
	if err != nil {
		return "", err
	}
	u.User = url.UserPassword("oauth2", f.token)
	u.Path = "/" + ev.Repo + ".git"
	return u.String(), nil
}

func (f *Forge) SetStatus(ev forge.Event, st forge.Status) error {
	state := map[string]string{
		"pending": "pending", "running": "pending", "success": "success",
		"failed": "failure", "skipped": "success", "canceling": "pending", "canceled": "error",
	}[st.State]
	desc := st.Description
	if len(desc) > 140 {
		desc = desc[:137] + "..."
	}
	return f.call(f.auth(), http.MethodPost, "/repos/"+ev.Repo+"/statuses/"+ev.Sha, map[string]string{
		"state": state, "context": st.Context, "description": desc, "target_url": st.TargetURL,
	}, nil)
}

// EnableLogin lets people sign in with Forgejo as an OAuth2 provider.
func (f *Forge) EnableLogin(clientID, clientSecret string) {
	f.clientID, f.clientSecret = clientID, clientSecret
}

func (f *Forge) AuthURL(state, redirect string) string {
	return f.base + "/login/oauth/authorize?" + url.Values{
		"client_id": {f.clientID}, "redirect_uri": {redirect}, "state": {state}, "response_type": {"code"},
	}.Encode()
}

// Login trades the code for a user token, reads who signed in and their repository access,
// then drops the token.
func (f *Forge) Login(code, redirect string) (forge.User, error) {
	var u forge.User
	form := url.Values{
		"client_id": {f.clientID}, "client_secret": {f.clientSecret},
		"code": {code}, "redirect_uri": {redirect}, "grant_type": {"authorization_code"},
	}
	req, err := http.NewRequest(http.MethodPost, f.base+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return u, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := f.http.Do(req)
	if err != nil {
		return u, err
	}
	defer resp.Body.Close()
	var tok struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tok); err != nil {
		return u, fmt.Errorf("forgejo token: %s: %w", resp.Status, err)
	}
	if tok.AccessToken == "" {
		return u, fmt.Errorf("forgejo token: %s", tok.Error)
	}
	auth := "token " + tok.AccessToken

	var me struct {
		Login string `json:"login"`
		Name  string `json:"full_name"`
	}
	if err := f.call(auth, http.MethodGet, "/user", nil, &me); err != nil {
		return u, err
	}
	u.Login, u.Name, u.Repos = me.Login, me.Name, map[string]forge.Access{}
	if u.Name == "" {
		u.Name = me.Login
	}
	for page := 1; ; page++ {
		var repos []struct {
			FullName    string `json:"full_name"`
			Permissions struct {
				Admin bool `json:"admin"`
				Push  bool `json:"push"`
				Pull  bool `json:"pull"`
			} `json:"permissions"`
		}
		if err := f.call(auth, http.MethodGet, fmt.Sprintf("/user/repos?limit=50&page=%d", page), nil, &repos); err != nil {
			return u, err
		}
		for _, rp := range repos {
			switch {
			case rp.Permissions.Push || rp.Permissions.Admin:
				u.Repos[rp.FullName] = forge.Write
			case rp.Permissions.Pull:
				u.Repos[rp.FullName] = forge.Read
			}
		}
		if len(repos) < 50 {
			break
		}
	}
	return u, nil
}

// CreateRelease publishes a Forgejo release, creating the tag first when it does not exist
// and a message is given (annotated tag). Without a message Forgejo creates a lightweight tag itself.
func (f *Forge) CreateRelease(ev forge.Event, r forge.Release) (string, error) {
	target := r.Ref
	if target == "" {
		target = ev.Sha
	}
	if r.TagMessage != "" {
		err := f.call(f.auth(), http.MethodGet, "/repos/"+ev.Repo+"/tags/"+url.PathEscape(r.TagName), nil, nil)
		if errors.Is(err, forge.ErrNotFound) {
			c, err := f.commitInfo(ev, target)
			if err != nil {
				return "", err
			}
			if err := f.call(f.auth(), http.MethodPost, "/repos/"+ev.Repo+"/tags", map[string]string{
				"tag_name": r.TagName, "target": c.sha, "message": r.TagMessage,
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
	name := r.Name
	if name == "" {
		name = r.TagName
	}
	var out struct {
		HTMLURL string `json:"html_url"`
	}
	err := f.call(f.auth(), http.MethodPost, "/repos/"+ev.Repo+"/releases", map[string]string{
		"tag_name": r.TagName, "target_commitish": target, "name": name, "body": strings.TrimSpace(body),
	}, &out)
	return out.HTMLURL, err
}

var (
	_ forge.Forge    = (*Forge)(nil)
	_ forge.Login    = (*Forge)(nil)
	_ forge.Releaser = (*Forge)(nil)
)
