package auth

import (
	"crypto/subtle"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// Routes serves the sign in flow. The sign in page itself belongs to the UI.
func (a *Auth) Routes(rt gin.IRouter) {
	if a.login == nil {
		return
	}
	rt.GET("/auth/start", func(c *gin.Context) {
		w := c.Writer
		r := c.Request
		state := random()
		http.SetCookie(w, a.cookie(stateCookie, state+"|"+safeNext(r.URL.Query().Get("next")), 10*time.Minute))
		http.Redirect(w, r, a.login.AuthURL(state, a.publicURL+"/auth/callback"), http.StatusSeeOther)
	})

	rt.GET("/auth/callback", func(c *gin.Context) {
		w := c.Writer
		r := c.Request
		var state, next string
		ck, err := r.Cookie(stateCookie)
		if err == nil {
			state, next, _ = strings.Cut(ck.Value, "|")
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
		if err := a.sessions.CreateSession(Session{ID: hash(token), Login: u.Login, Name: u.Name, Repos: u.Repos, Expires: time.Now().Add(sessionTTL)}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		log.Printf("sign in: %s, %d repositories", u.Login, len(u.Repos))
		http.SetCookie(w, a.cookie(sessionCookie, token, sessionTTL))
		http.Redirect(w, r, safeNext(next), http.StatusSeeOther)
	})

	rt.POST("/auth/logout", func(c *gin.Context) {
		w := c.Writer
		r := c.Request
		if o := r.Header.Get("Origin"); o != "" && o != a.origin(r) {
			http.Error(w, "cross-site request", http.StatusForbidden)
			return
		}
		if ck, err := r.Cookie(sessionCookie); err == nil {
			a.sessions.DeleteSession(hash(ck.Value))
		}
		http.SetCookie(w, a.cookie(sessionCookie, "", -1))
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	})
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
