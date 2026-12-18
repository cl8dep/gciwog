// Package bitbucket implements forge.Forge for Bitbucket Cloud.
package bitbucket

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

const (
	apiBase = "https://api.bitbucket.org/2.0"
	webBase = "https://bitbucket.org"
)

// Forge talks to Bitbucket Cloud.
// Two auth modes are supported:
//   - Repository/workspace access token (recommended): set only BITBUCKET_TOKEN.
//     Uses "Authorization: Bearer <token>" for API calls and
//     "x-token-auth:<token>" as Git clone credentials.
//   - Username + Atlassian API token (legacy): set BITBUCKET_USERNAME and BITBUCKET_TOKEN.
//     Uses HTTP Basic auth and "<username>:<token>" for clone.
type Forge struct {
	username string // empty when using Bearer token auth
	token    string
	secret   []byte
	http     *http.Client

	clientID, clientSecret string // OAuth2 for user sign-in
}

func New(username, token, webhookSecret string) (*Forge, error) {
	if token == "" || webhookSecret == "" {
		return nil, errors.New("BITBUCKET_TOKEN and BITBUCKET_WEBHOOK_SECRET are required")
	}
	return &Forge{
		username: username,
		token:    token,
		secret:   []byte(webhookSecret),
		http:     &http.Client{Timeout: 15 * time.Second},
	}, nil
}

func (f *Forge) auth() string {
	if f.username == "" {
		return "Bearer " + f.token
	}
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(f.username+":"+f.token))
}

type bbUser struct {
	AccountID   string `json:"account_id"`
	DisplayName string `json:"display_name"`
	Links       struct {
		Avatar struct {
			Href string `json:"href"`
		} `json:"avatar"`
	} `json:"links"`
}

func (u bbUser) author() *forge.Author {
	if u.DisplayName == "" {
		return nil
	}
	return &forge.Author{ID: u.AccountID, Name: u.DisplayName, Avatar: u.Links.Avatar.Href}
}

func parseAuthorName(raw string) string {
	name, _, _ := strings.Cut(raw, " <")
	return name
}

// call sends a Bitbucket API request using a full URL.
func (f *Forge) call(auth, method, rawURL string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, rawURL, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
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
		return fmt.Errorf("bitbucket %s %s: %s: %s", method, rawURL, resp.Status, data)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

func (f *Forge) validSig(body []byte, header string) bool {
	after, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return false
	}
	sig, err := hex.DecodeString(after)
	if err != nil || len(sig) == 0 {
		return false
	}
	mac := hmac.New(sha256.New, f.secret)
	mac.Write(body)
	return hmac.Equal(sig, mac.Sum(nil))
}

func (f *Forge) ParseWebhook(r *http.Request) (*forge.Event, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 25<<20))
	if err != nil {
		return nil, err
	}
	if !f.validSig(body, r.Header.Get("X-Hub-Signature")) {
		return nil, errors.New("invalid signature")
	}
	switch r.Header.Get("X-Event-Key") {
	case "repo:push":
		return f.parsePush(body)
	case "pullrequest:created", "pullrequest:updated":
		return f.parsePR(body)
	default:
		return nil, nil
	}
}

func (f *Forge) parsePush(body []byte) (*forge.Event, error) {
	var p struct {
		Push struct {
			Changes []struct {
				New *struct {
					Type   string `json:"type"`
					Name   string `json:"name"`
					Target struct {
						Hash    string `json:"hash"`
						Message string `json:"message"`
						Author  struct {
							Raw string `json:"raw"`
						} `json:"author"`
						Links struct {
							HTML struct {
								Href string `json:"href"`
							} `json:"html"`
						} `json:"links"`
					} `json:"target"`
				} `json:"new"`
				Old *struct {
					Target struct {
						Hash string `json:"hash"`
					} `json:"target"`
				} `json:"old"`
				Closed bool `json:"closed"`
			} `json:"changes"`
		} `json:"push"`
		Repository struct {
			FullName   string `json:"full_name"`
			Mainbranch struct {
				Name string `json:"name"`
			} `json:"mainbranch"`
		} `json:"repository"`
		Actor bbUser `json:"actor"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, err
	}
	for _, ch := range p.Push.Changes {
		if ch.Closed || ch.New == nil {
			continue
		}
		t := ch.New.Target
		title, _, _ := strings.Cut(t.Message, "\n")
		before := ""
		if ch.Old != nil {
			before = ch.Old.Target.Hash
		}
		return &forge.Event{
			Repo:          p.Repository.FullName,
			Ref:           ch.New.Name,
			Sha:           t.Hash,
			Before:        before,
			Tag:           ch.New.Type == "tag",
			DefaultBranch: p.Repository.Mainbranch.Name,
			Title:         title,
			CommitAuthor:  parseAuthorName(t.Author.Raw),
			CommitURL:     t.Links.HTML.Href,
			Author:        p.Actor.author(),
		}, nil
	}
	return nil, nil
}

func (f *Forge) parsePR(body []byte) (*forge.Event, error) {
	var p struct {
		PullRequest struct {
			ID    int    `json:"id"`
			Title string `json:"title"`
			Links struct {
				HTML struct {
					Href string `json:"href"`
				} `json:"html"`
			} `json:"links"`
			Source struct {
				Branch struct {
					Name string `json:"name"`
				} `json:"branch"`
				Commit struct {
					Hash string `json:"hash"`
				} `json:"commit"`
				Repository struct {
					FullName string `json:"full_name"`
				} `json:"repository"`
			} `json:"source"`
			Destination struct {
				Branch struct {
					Name string `json:"name"`
				} `json:"branch"`
				Commit struct {
					Hash string `json:"hash"`
				} `json:"commit"`
			} `json:"destination"`
		} `json:"pullrequest"`
		Repository struct {
			FullName   string `json:"full_name"`
			Mainbranch struct {
				Name string `json:"name"`
			} `json:"mainbranch"`
		} `json:"repository"`
		Actor bbUser `json:"actor"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, err
	}
	pr := p.PullRequest
	if pr.Source.Repository.FullName != p.Repository.FullName {
		// ponytail: Bitbucket keeps a fork's commits out of the destination repository, so gciwog could not
		// read, clone or report on them there. Supporting forks needs reads and clones from the fork itself.
		slog.Info(fmt.Sprintf("bitbucket: %s#%d comes from a fork, which Bitbucket support does not run", p.Repository.FullName, pr.ID))
		return nil, nil
	}
	return &forge.Event{
		Repo:          p.Repository.FullName,
		Ref:           pr.Source.Branch.Name,
		Sha:           pr.Source.Commit.Hash,
		DefaultBranch: p.Repository.Mainbranch.Name,
		Title:         pr.Title,
		Author:        p.Actor.author(),
		MergeRequest: &forge.MergeRequest{
			IID:          pr.ID,
			Title:        pr.Title,
			URL:          pr.Links.HTML.Href,
			TargetBranch: pr.Destination.Branch.Name,
			TargetSha:    pr.Destination.Commit.Hash,
		},
	}, nil
}

func (f *Forge) ReadFile(ev forge.Event, path string) ([]byte, error) {
	rawURL := apiBase + "/repositories/" + ev.Repo + "/src/" + url.PathEscape(ev.Sha) + "/" + path
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", f.auth())
	resp, err := f.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, forge.ErrNotFound
	}
	if resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
		return nil, fmt.Errorf("bitbucket src %s: %s: %s", path, resp.Status, data)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 25<<20))
}

func (f *Forge) ChangedFiles(ev forge.Event, base string) ([]string, error) {
	var files []string
	nextURL := apiBase + "/repositories/" + ev.Repo + "/diffstat/" + url.PathEscape(base) + ".." + url.PathEscape(ev.Sha) + "?pagelen=100"
	for nextURL != "" {
		var page struct {
			Values []struct {
				Old *struct {
					Path string `json:"path"`
				} `json:"old"`
				New *struct {
					Path string `json:"path"`
				} `json:"new"`
			} `json:"values"`
			Next string `json:"next"`
		}
		if err := f.call(f.auth(), http.MethodGet, nextURL, nil, &page); err != nil {
			return nil, err
		}
		for _, v := range page.Values {
			if v.New != nil {
				files = append(files, v.New.Path)
			}
			if v.Old != nil && (v.New == nil || v.Old.Path != v.New.Path) {
				files = append(files, v.Old.Path)
			}
		}
		nextURL = page.Next
	}
	return files, nil
}

type bbBranchTarget struct {
	Hash    string `json:"hash"`
	Message string `json:"message"`
	Author  struct {
		Raw string `json:"raw"`
	} `json:"author"`
	Links struct {
		HTML struct {
			Href string `json:"href"`
		} `json:"html"`
	} `json:"links"`
}

func (f *Forge) commitFor(repo, ref string) (sha, title, author, commitURL string, err error) {
	var out struct {
		Target bbBranchTarget `json:"target"`
	}
	branchErr := f.call(f.auth(), http.MethodGet, apiBase+"/repositories/"+repo+"/refs/branches/"+url.PathEscape(ref), nil, &out)
	if branchErr != nil {
		if err2 := f.call(f.auth(), http.MethodGet, apiBase+"/repositories/"+repo+"/refs/tags/"+url.PathEscape(ref), nil, &out); err2 != nil {
			return "", "", "", "", branchErr
		}
	}
	t := out.Target
	title, _, _ = strings.Cut(t.Message, "\n")
	return t.Hash, title, parseAuthorName(t.Author.Raw), t.Links.HTML.Href, nil
}

func (f *Forge) Resolve(ev forge.Event) (forge.Event, error) {
	var repo struct {
		Mainbranch struct {
			Name string `json:"name"`
		} `json:"mainbranch"`
	}
	if err := f.call(f.auth(), http.MethodGet, apiBase+"/repositories/"+ev.Repo, nil, &repo); err != nil {
		return ev, err
	}
	ev.DefaultBranch = repo.Mainbranch.Name
	if ev.Ref == "" {
		ev.Ref = repo.Mainbranch.Name
	}
	sha, title, author, commitURL, err := f.commitFor(ev.Repo, ev.Ref)
	if err != nil {
		return ev, err
	}
	ev.Sha, ev.Title, ev.CommitAuthor, ev.CommitURL = sha, title, author, commitURL
	return ev, nil
}

func (f *Forge) OpenMergeRequests(ev forge.Event) ([]int, error) {
	var out []int
	q := url.Values{
		"state":   {"OPEN"},
		"q":       {`source.branch.name="` + ev.Ref + `"`},
		"fields":  {"values.id,next"},
		"pagelen": {"50"},
	}
	nextURL := apiBase + "/repositories/" + ev.Repo + "/pullrequests?" + q.Encode()
	for nextURL != "" {
		var page struct {
			Values []struct {
				ID int `json:"id"`
			} `json:"values"`
			Next string `json:"next"`
		}
		if err := f.call(f.auth(), http.MethodGet, nextURL, nil, &page); err != nil {
			return nil, err
		}
		for _, pr := range page.Values {
			out = append(out, pr.ID)
		}
		nextURL = page.Next
	}
	return out, nil
}

func (f *Forge) ListFiles(ev forge.Event) ([]string, error) {
	// ponytail: O(dirs) HTTP calls; acceptable for typical repo sizes
	return f.listDir(ev, "")
}

func (f *Forge) listDir(ev forge.Event, dir string) ([]string, error) {
	var files []string
	nextURL := apiBase + "/repositories/" + ev.Repo + "/src/" + url.PathEscape(ev.Sha) + "/" + dir + "?pagelen=100&fields=values.path,values.type,next"
	for nextURL != "" {
		var page struct {
			Values []struct {
				Path string `json:"path"`
				Type string `json:"type"`
			} `json:"values"`
			Next string `json:"next"`
		}
		if err := f.call(f.auth(), http.MethodGet, nextURL, nil, &page); err != nil {
			return nil, err
		}
		for _, v := range page.Values {
			switch v.Type {
			case "commit_file":
				files = append(files, v.Path)
			case "commit_directory":
				sub, err := f.listDir(ev, v.Path+"/")
				if err != nil {
					return nil, err
				}
				files = append(files, sub...)
			}
		}
		nextURL = page.Next
	}
	return files, nil
}

func (f *Forge) CloneURL(ev forge.Event) (string, error) {
	u, err := url.Parse(webBase)
	if err != nil {
		return "", err
	}
	gitUser := f.username
	if gitUser == "" {
		gitUser = "x-token-auth"
	}
	u.User = url.UserPassword(gitUser, f.token)
	u.Path = "/" + ev.Repo + ".git"
	return u.String(), nil
}

func (f *Forge) SetStatus(ev forge.Event, st forge.Status) error {
	state := map[string]string{
		"pending": "INPROGRESS", "running": "INPROGRESS",
		"success": "SUCCESSFUL", "skipped": "SUCCESSFUL",
		"failed":    "FAILED",
		"canceling": "STOPPED", "canceled": "STOPPED",
	}[st.State]
	desc := st.Description
	if len(desc) > 255 {
		desc = desc[:252] + "..."
	}
	return f.call(f.auth(), http.MethodPost,
		apiBase+"/repositories/"+ev.Repo+"/commit/"+ev.Sha+"/statuses/build",
		map[string]string{
			"state": state, "key": st.Context, "name": st.Context,
			"url": st.TargetURL, "description": desc,
		}, nil)
}

// EnableLogin lets people sign in with Bitbucket as an OAuth2 provider.
func (f *Forge) EnableLogin(clientID, clientSecret string) {
	f.clientID, f.clientSecret = clientID, clientSecret
}

func (f *Forge) AuthURL(state, redirect string) string {
	return webBase + "/site/oauth2/authorize?" + url.Values{
		"client_id": {f.clientID}, "redirect_uri": {redirect},
		"state": {state}, "response_type": {"code"},
	}.Encode()
}

func (f *Forge) Login(code, redirect string) (forge.User, error) {
	var u forge.User
	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirect},
	}
	req, err := http.NewRequest(http.MethodPost, webBase+"/site/oauth2/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return u, err
	}
	req.SetBasicAuth(f.clientID, f.clientSecret)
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
		return u, fmt.Errorf("bitbucket token: %s: %w", resp.Status, err)
	}
	if tok.AccessToken == "" {
		return u, fmt.Errorf("bitbucket token: %s", tok.Error)
	}
	bearerAuth := "Bearer " + tok.AccessToken

	var me struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
	}
	if err := f.call(bearerAuth, http.MethodGet, apiBase+"/user", nil, &me); err != nil {
		return u, err
	}
	u.Login = me.Username
	u.Name = me.DisplayName
	if u.Name == "" {
		u.Name = me.Username
	}
	u.Repos = map[string]forge.Access{}
	nextURL := apiBase + "/user/permissions/repositories?pagelen=100"
	for nextURL != "" {
		var page struct {
			Values []struct {
				Permission string `json:"permission"`
				Repository struct {
					FullName string `json:"full_name"`
				} `json:"repository"`
			} `json:"values"`
			Next string `json:"next"`
		}
		if err := f.call(bearerAuth, http.MethodGet, nextURL, nil, &page); err != nil {
			return u, err
		}
		for _, rp := range page.Values {
			switch rp.Permission {
			case "admin", "write":
				u.Repos[rp.Repository.FullName] = forge.Write
			case "read":
				u.Repos[rp.Repository.FullName] = forge.Read
			}
		}
		nextURL = page.Next
	}
	return u, nil
}

var (
	_ forge.Forge = (*Forge)(nil)
	_ forge.Login = (*Forge)(nil)
)
