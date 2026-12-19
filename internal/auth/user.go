package auth

import (
	"net/http"

	"gciwog/internal/forge"
)

// User is who makes a request.
type User struct {
	Forge       string // the forge the user signed in through
	Login, Name string
	Admin       bool
	Local       bool // local mode: nobody signed in, the request comes from this machine
	ReadOnly    bool // read-only mode: a guest who reads every repository
	repos       map[string]forge.Access
}

// Can tells whether u has at least need on repo. Admins can do anything.
func (u *User) Can(repo string, need forge.Access) bool {
	if u.ReadOnly {
		return need <= forge.Read
	}
	return u.Admin || u.repos[repo] >= need
}

// Repos lists the repositories u can read, or nil for every one.
func (u *User) Repos() []string {
	if u.Admin || u.ReadOnly {
		return nil
	}
	out := []string{}
	for repo, access := range u.repos {
		if access >= forge.Read {
			out = append(out, repo)
		}
	}
	return out
}

type ctxKey struct{}

// From returns the user that API put on the request.
func From(r *http.Request) *User {
	u, _ := r.Context().Value(ctxKey{}).(*User)
	return u
}
