// Package forge defines what the coordinator needs from a git host, independent of any vendor.
package forge

import (
	"errors"
	"net/http"
)

// Event is a push that should run a pipeline, in forge-neutral terms.
type Event struct {
	Repo string // owner/name
	Ref  string // branch, or tag when Tag is set
	Sha  string // always a commit, for a tag too
	Tag  bool   `json:",omitempty"`
	// TagMessage is an annotated tag's message.
	TagMessage string `json:",omitempty"`
	// Before is the commit the branch pointed to before the push; empty or zeros for a new branch.
	Before string
	Scope  string // forge-specific credential scope, e.g. a GitHub App installation ID

	DefaultBranch string

	Title        string // first line of the commit message
	CommitAuthor string // name of the commit's author, for CI_COMMIT_AUTHOR
	CommitURL    string // commit page on the forge
	// Author is who triggered the event, like GitLab's pipeline user; nil when the forge does not say.
	Author *Author `json:",omitempty"`

	// MergeRequest is set when the event is a change to a pull or merge request: Ref is its source branch.
	// Fork is the source repository (owner/name) when the request comes from a fork: Ref is a branch of the fork.
	Fork         string        `json:",omitempty"`
	MergeRequest *MergeRequest `json:",omitempty"`
	// OpenMergeRequests are the open requests whose source is Ref, for a push; GitLab's CI_OPEN_MERGE_REQUESTS.
	OpenMergeRequests []int `json:",omitempty"`
}

// EventType returns "tag", "pull_request" or "push".
func (e Event) EventType() string {
	if e.Tag {
		return "tag"
	}
	if e.MergeRequest != nil {
		return "pull_request"
	}
	return "push"
}

// Author is a forge user. ID is the forge's own, and Avatar an image URL when the forge has one.
type Author struct {
	ID     string `json:",omitempty"`
	Login  string `json:",omitempty"` // the forge's login, which sign in matches; empty when the forge gives only a display name
	Name   string
	Avatar string `json:",omitempty"`
}

// MergeRequest is a pull request (GitHub) or merge request (GitLab).
type MergeRequest struct {
	IID          int
	Title        string
	URL          string
	TargetBranch string
	TargetSha    string
	Labels       []string
	Draft        bool
}

// Status is reported back to the forge for one job of a commit.
type Status struct {
	Context     string
	State       string // pending, running, success, failed, skipped
	Description string
	TargetURL   string
}

var ErrNotFound = errors.New("not found")

// Forge is everything the coordinator needs from a git host.
// Release is what a job's release keyword asks for.
type Release struct {
	TagName     string
	TagMessage  string        `json:",omitempty"` // makes an annotated tag when the tag does not exist yet
	Name        string        `json:",omitempty"`
	Description string        `json:",omitempty"`
	Ref         string        `json:",omitempty"` // commit or branch to tag when the tag does not exist yet
	Links       []ReleaseLink `json:",omitempty"`
}

type ReleaseLink struct{ Name, URL string }

// Releaser is a forge that publishes releases. A forge without it never creates one.
type Releaser interface {
	// CreateRelease publishes r in ev.Repo and returns its page.
	CreateRelease(ev Event, r Release) (url string, err error)
}

type Forge interface {
	// ParseWebhook verifies and decodes a delivery. A nil event means "nothing to run".
	ParseWebhook(r *http.Request) (*Event, error)
	// ReadFile returns a file of ev.Repo at ev.Sha (a commit, branch or tag; empty: the default branch), or ErrNotFound.
	ReadFile(ev Event, path string) ([]byte, error)
	// ChangedFiles lists the files that differ between base and ev.Sha, for rules:changes.
	ChangedFiles(ev Event, base string) ([]string, error)
	// Resolve fills in Sha and DefaultBranch for ev.Repo at ev.Ref (empty: the default branch), for trigger:project.
	Resolve(ev Event) (Event, error)
	// OpenMergeRequests lists the numbers of the open requests from ev.Ref into ev.Repo.
	OpenMergeRequests(ev Event) ([]int, error)
	// ListFiles returns the path of every file at ev.Sha, for rules:exists.
	ListFiles(ev Event) ([]string, error)
	// CloneURL returns a URL the runner can clone, credentials included.
	CloneURL(ev Event) (string, error)
	SetStatus(ev Event, st Status) error
}

// Access is what a person may do with a repository's pipelines.
type Access int

const (
	NoAccess Access = iota
	Read            // see pipelines, logs and artifacts
	Write           // also run, retry and cancel jobs
)

// User is a person signed in through the forge, with their access to the repositories the forge
// lets gciwog see. The forge's token for them is not kept.
type User struct {
	Login, Name string
	Repos       map[string]Access
}

// Login signs people in with their forge account (OAuth).
type Login interface {
	// AuthURL is the forge page that asks the person to sign in and comes back to redirect with a code.
	AuthURL(state, redirect string) string
	// Login trades the code for the person and their repository access.
	Login(code, redirect string) (User, error)
}
