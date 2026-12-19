package auth

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// Routes serves the sign in flow. The sign in page itself belongs to the UI.
func (a *Auth) Routes(rt gin.IRouter) {
	if !a.Enabled() {
		return
	}

	// providers returns the sorted list of configured login provider names.
	rt.GET("/auth/providers", func(c *gin.Context) {
		names := make([]string, 0, len(a.logins))
		for name := range a.logins {
			names = append(names, name)
		}
		sort.Strings(names)
		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, "application/json", mustJSON(names))
	})

	rt.GET("/auth/start", func(c *gin.Context) {
		w := c.Writer
		r := c.Request
		provider := r.URL.Query().Get("provider")
		login, ok := a.logins[provider]
		if !ok {
			http.Error(w, "unknown provider", http.StatusBadRequest)
			return
		}
		state := random()
		// cookie stores state|next|provider so the callback knows which login to use.
		http.SetCookie(w, a.cookie(stateCookie, state+"|"+safeNext(r.URL.Query().Get("next"))+"|"+provider, 10*time.Minute))
		http.Redirect(w, r, login.AuthURL(state, a.publicURL+"/auth/callback"), http.StatusSeeOther)
	})

	rt.GET("/auth/callback", func(c *gin.Context) {
		w := c.Writer
		r := c.Request
		var state, next, provider string
		ck, err := r.Cookie(stateCookie)
		if err == nil {
			parts := strings.SplitN(ck.Value, "|", 3)
			if len(parts) == 3 {
				state, next, provider = parts[0], parts[1], parts[2]
			}
		}
		got := r.URL.Query().Get("state")
		login := a.logins[provider]
		if err != nil || got == "" || login == nil || subtle.ConstantTimeCompare([]byte(state), []byte(got)) != 1 {
			http.Error(w, "the sign in expired or did not start here; try again", http.StatusBadRequest)
			return
		}
		http.SetCookie(w, a.cookie(stateCookie, "", -1))
		u, err := login.Login(r.URL.Query().Get("code"), a.publicURL+"/auth/callback")
		if err != nil {
			slog.Error(fmt.Sprintf("sign in: %v", err))
			http.Error(w, "sign in failed", http.StatusBadGateway)
			return
		}
		// Any forge account can authorize the App; only those with something to see get a session.
		if len(u.Repos) == 0 && !slices.Contains(a.admins, u.Login) {
			slog.Info(fmt.Sprintf("sign in: %s has no repositories on %s, refused", u.Login, provider))
			http.Error(w, u.Login+" has no access to a repository with gciwog installed. Ask the repository's owner for access.", http.StatusForbidden)
			return
		}
		token := random()
		if err := a.sessions.CreateSession(Session{ID: hash(token), Forge: provider, Login: u.Login, Name: u.Name, Repos: u.Repos, Expires: time.Now().Add(sessionTTL)}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		slog.Info(fmt.Sprintf("sign in: %s via %s, %d repositories", u.Login, provider, len(u.Repos)))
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

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
