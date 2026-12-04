// Package auth signs people in through the forge and decides what they may see and do.
// Without a forge login it falls back to local mode: only requests from this machine, as admin.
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
	login     forge.Login // nil: local mode
	sessions  Sessions
	admins    []string
	publicURL string
}

// New signs people in through login; admins are forge logins. A nil login means local mode.
func New(login forge.Login, sessions Sessions, admins []string, publicURL string) *Auth {
	return &Auth{login: login, sessions: sessions, admins: admins, publicURL: strings.TrimSuffix(publicURL, "/")}
}

// Enabled tells whether people sign in, as opposed to local mode.
func (a *Auth) Enabled() bool { return a.login != nil }
