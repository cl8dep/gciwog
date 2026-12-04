// Package auth signs people in through the forge and decides what they may see and do.
// Without a forge login it falls back to local mode: only requests from this machine, as admin.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"log"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"gciwog/internal/forge"
	"gciwog/internal/store"
	"github.com/go-chi/chi/v5"
)

const (
	sessionCookie = "gciwog_session"
	stateCookie   = "gciwog_oauth"
	// Repository access is read once at sign in, so a revoked access lasts until the session ends.
	sessionTTL = 8 * time.Hour
)

// User is who makes a request.
type User struct {
	Login, Name string
	Admin       bool
	Local       bool // local mode: nobody signed in, the request comes from this machine
	repos       map[string]forge.Access
}

// Can tells whether u has at least need on repo. Admins can do anything.
func (u *User) Can(repo string, need forge.Access) bool {
	return u.Admin || u.repos[repo] >= need
}

type ctxKey struct{}

// From returns the user that Require put on the request.
func From(r *http.Request) *User {
	u, _ := r.Context().Value(ctxKey{}).(*User)
	return u
}

type Auth struct {
	login     forge.Login // nil: local mode
	store     *store.Store
	admins    []string
	publicURL string
}

// New signs people in through login; admins are forge logins. A nil login means local mode.
func New(login forge.Login, st *store.Store, admins []string, publicURL string) *Auth {
	return &Auth{login: login, store: st, admins: admins, publicURL: strings.TrimSuffix(publicURL, "/")}
}

// Enabled tells whether people sign in, as opposed to local mode.
func (a *Auth) Enabled() bool { return a.login != nil }

// Require lets a request through with its user, or sends it to sign in.
func (a *Auth) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); r.Method != http.MethodGet && r.Method != http.MethodHead && o != "" && o != a.origin(r) {
			http.Error(w, "cross-site request", http.StatusForbidden)
			return
		}
		u := a.user(w, r)
		if u == nil {
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, u)))
	})
}

func (a *Auth) origin(r *http.Request) string {
	if a.login != nil {
		if u, err := url.Parse(a.publicURL); err == nil {
			return u.Scheme + "://" + u.Host
		}
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// user finds who makes r, or answers it and returns nil.
func (a *Auth) user(w http.ResponseWriter, r *http.Request) *User {
	if a.login == nil {
		// Anyone reaching the server through a proxy or tunnel is not on this machine.
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		ip := net.ParseIP(host)
		proxied := r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Cf-Connecting-Ip") != ""
		if ip == nil || !ip.IsLoopback() || proxied {
			http.Error(w, "sign in is not set up, so gciwog only answers on this machine", http.StatusForbidden)
			return nil
		}
		return &User{Login: "local", Name: "Local", Admin: true, Local: true}
	}
	if c, err := r.Cookie(sessionCookie); err == nil {
		s, err := a.store.Session(hash(c.Value))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return nil
		}
		if s != nil {
			return &User{Login: s.Login, Name: s.Name, Admin: slices.Contains(a.admins, s.Login), repos: s.Repos}
		}
	}
	if r.Method != http.MethodGet {
		http.Error(w, "sign in first", http.StatusUnauthorized)
		return nil
	}
	http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
	return nil
}

// Routes serves the sign in flow. The sign in page itself belongs to the UI.
func (a *Auth) Routes(rt chi.Router) {
	if a.login == nil {
		return
	}
	rt.Get("/auth/start", func(w http.ResponseWriter, r *http.Request) {
		state := random()
		http.SetCookie(w, a.cookie(stateCookie, state+"|"+safeNext(r.URL.Query().Get("next")), 10*time.Minute))
		http.Redirect(w, r, a.login.AuthURL(state, a.publicURL+"/auth/callback"), http.StatusSeeOther)
	})

	rt.Get("/auth/callback", func(w http.ResponseWriter, r *http.Request) {
		var state, next string
		c, err := r.Cookie(stateCookie)
		if err == nil {
			state, next, _ = strings.Cut(c.Value, "|")
		}
		got := r.URL.Query().Get("state")
		if err != nil || got == "" || subtle.ConstantTimeCompare([]byte(state), []byte(got)) != 1 {
			http.Error(w, "the sign in expired or did not start here; try again", http.StatusBadRequest)
			return
		}
		http.SetCookie(w, a.cookie(stateCookie, "", -1))
		u, err := a.login.Login(r.URL.Query().Get("code"), a.publicURL+"/auth/callback")
		if err != nil {
			log.Printf("sign in: %v", err)
			http.Error(w, "sign in failed", http.StatusBadGateway)
			return
		}
		// Any forge account can authorize the App; only those with something to see get a session.
		if len(u.Repos) == 0 && !slices.Contains(a.admins, u.Login) {
			log.Printf("sign in: %s has no repository where the app is installed, refused", u.Login)
			http.Error(w, u.Login+" has no access to a repository where gciwog is installed. Ask the repository's owner for access.", http.StatusForbidden)
			return
		}
		token := random()
		if err := a.store.CreateSession(&store.Session{ID: hash(token), Login: u.Login, Name: u.Name, Repos: u.Repos, Expires: time.Now().Add(sessionTTL)}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		log.Printf("sign in: %s, %d repositories", u.Login, len(u.Repos))
		http.SetCookie(w, a.cookie(sessionCookie, token, sessionTTL))
		http.Redirect(w, r, safeNext(next), http.StatusSeeOther)
	})

	rt.Post("/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); o != "" && o != a.origin(r) {
			http.Error(w, "cross-site request", http.StatusForbidden)
			return
		}
		if c, err := r.Cookie(sessionCookie); err == nil {
			a.store.DeleteSession(hash(c.Value))
		}
		http.SetCookie(w, a.cookie(sessionCookie, "", -1))
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	})
}

// ExpireSessions deletes finished sessions now and then every hour.
func (a *Auth) ExpireSessions() {
	for ; ; time.Sleep(time.Hour) {
		if err := a.store.DeleteExpiredSessions(time.Now()); err != nil {
			log.Printf("sessions: %v", err)
		}
	}
}

func (a *Auth) cookie(name, value string, ttl time.Duration) *http.Cookie {
	c := &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: strings.HasPrefix(a.publicURL, "https://")}
	if ttl < 0 {
		c.MaxAge = -1
	} else {
		c.Expires = time.Now().Add(ttl)
	}
	return c
}

// safeNext keeps redirects on this server.
func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") {
		return "/"
	}
	return next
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
