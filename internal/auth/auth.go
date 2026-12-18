// Package auth signs people in through the forge and decides what they may see and do.
// Without a forge login it falls back to local mode: all requests are treated as admin.
package auth

import (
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

// Enabled tells whether people sign in, as opposed to local mode.
func (a *Auth) Enabled() bool { return len(a.logins) > 0 }
