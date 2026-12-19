// Package auth signs people in through the forge and decides what they may see and do.
// Without a forge login it falls back to local mode: all requests are treated as admin.
package auth

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"gciwog/internal/forge"
)

const (
	sessionCookie = "gciwog_session"
	stateCookie   = "gciwog_oauth"
	// Repository access is read once at sign in, so a revoked access lasts until the session ends.
	sessionTTL = 8 * time.Hour
)

type Auth struct {
	logins    map[string]forge.Login // nil/empty: local mode
	sessions  Sessions
	admins    []string
	publicURL string
	// ReadOnly serves everyone as a guest who can read every pipeline and change nothing.
	ReadOnly bool
}

// New signs people in through the given logins (name → provider); a nil or empty map means local mode.
func New(logins map[string]forge.Login, sessions Sessions, admins []string, publicURL string) *Auth {
	return &Auth{logins: logins, sessions: sessions, admins: admins, publicURL: strings.TrimSuffix(publicURL, "/")}
}

// CanRead tells whether login on forge could read repo when they last signed in through that forge; admins
// can read any. Someone who is not signed in, or whose session ended, is unknown and cannot.
func (a *Auth) CanRead(forgeName, login, repo string) bool {
	ss, err := a.sessions.LoginSessions(forgeName, login, time.Now())
	if err != nil {
		slog.Error(fmt.Sprintf("sessions: %v", err))
		return false
	}
	return slices.ContainsFunc(ss, func(s Session) bool {
		return a.isAdmin(s.Forge, s.Login) || s.Repos[repo] >= forge.Read
	})
}

// isAdmin tells whether login on forgeName is listed in the admins, as "forge:login". A bare login counts only
// when a single forge is connected, so it cannot match a same-named user of another forge.
func (a *Auth) isAdmin(forgeName, login string) bool {
	return slices.ContainsFunc(a.admins, func(e string) bool {
		if f, l, ok := strings.Cut(e, ":"); ok {
			return f == forgeName && l == login
		}
		return len(a.logins) == 1 && e == login
	})
}

// Enabled tells whether people sign in, as opposed to local mode.
func (a *Auth) Enabled() bool { return len(a.logins) > 0 }
