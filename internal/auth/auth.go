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

// CanRead tells whether login, as of the last time they signed in, can read repo. Admins can read any;
// someone who is not signed in, or whose session ended, is unknown and cannot.
func (a *Auth) CanRead(login, repo string) bool {
	if slices.Contains(a.admins, login) {
		return true
	}
	ss, err := a.sessions.LoginSessions(login, time.Now())
	if err != nil {
		slog.Error(fmt.Sprintf("sessions: %v", err))
		return false
	}
	return slices.ContainsFunc(ss, func(s Session) bool { return s.Repos[repo] >= forge.Read })
}

// Enabled tells whether people sign in, as opposed to local mode.
func (a *Auth) Enabled() bool { return len(a.logins) > 0 }
