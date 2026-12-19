package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"time"

	"gciwog/internal/forge"
)

// Session is a signed-in person. ID is the sha256 of the cookie, which is never stored.
type Session struct {
	ID          string
	Forge       string // the sign-in provider the person came through
	Login, Name string
	Repos       map[string]forge.Access
	Expires     time.Time
}

// Sessions keeps sessions. The store implements it.
type Sessions interface {
	CreateSession(Session) error
	// Session returns the session with id, or nil when there is none or it expired.
	Session(id string) (*Session, error)
	DeleteSession(id string) error
	// LoginSessions returns the sessions of login that did not expire.
	LoginSessions(forge, login string, now time.Time) ([]Session, error)
	DeleteExpiredSessions(now time.Time) error
}

// ExpireSessions deletes finished sessions now and then every hour.
func (a *Auth) ExpireSessions() {
	for ; ; time.Sleep(time.Hour) {
		if err := a.sessions.DeleteExpiredSessions(time.Now()); err != nil {
			slog.Error(fmt.Sprintf("sessions: %v", err))
		}
	}
}

func random() string {
	b := make([]byte, 32)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
