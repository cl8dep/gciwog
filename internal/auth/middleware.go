package auth

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"slices"

	"github.com/gin-gonic/gin"
)

// API lets a request through with its user. One without a session gets 401, and the app sends its user to sign in.
func (a *Auth) API(c *gin.Context) {
	r := c.Request
	if o := r.Header.Get("Origin"); r.Method != http.MethodGet && r.Method != http.MethodHead && o != "" && o != a.origin(r) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"message": "cross-site request"})
		return
	}
	u, status, msg := a.user(r)
	if u == nil {
		// The same body as every API error, so the app can show why.
		c.AbortWithStatusJSON(status, gin.H{"message": msg})
		return
	}
	c.Request = r.WithContext(context.WithValue(r.Context(), ctxKey{}, u))
	c.Next()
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

// user finds who makes r, or returns nil with the status and message to answer with.
func (a *Auth) user(r *http.Request) (*User, int, string) {
	if a.login == nil {
		// Anyone reaching the server through a proxy or tunnel is not on this machine.
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		ip := net.ParseIP(host)
		proxied := r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Cf-Connecting-Ip") != ""
		if ip == nil || !ip.IsLoopback() || proxied {
			return nil, http.StatusForbidden, "sign in is not set up, so gciwog only answers on this machine"
		}
		return &User{Login: "local", Name: "Local", Admin: true, Local: true}, 0, ""
	}
	if c, err := r.Cookie(sessionCookie); err == nil {
		s, err := a.sessions.Session(hash(c.Value))
		if err != nil {
			return nil, http.StatusInternalServerError, err.Error()
		}
		if s != nil {
			return &User{Login: s.Login, Name: s.Name, Admin: slices.Contains(a.admins, s.Login), repos: s.Repos}, 0, ""
		}
	}
	return nil, http.StatusUnauthorized, "sign in first"
}
