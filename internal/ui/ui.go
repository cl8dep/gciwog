// Package ui serves the web app built into gciwog/web. The app reads everything from /api/v1.
package ui

import (
	"bytes"
	"html"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"

	"gciwog/internal/auth"
	"gciwog/web"
)

// Routes serves sign in, the app's files, and index.html for every other page so the app's router shows it.
func Routes(e *gin.Engine, a *auth.Auth, publicURL string) {
	a.Routes(e)
	dist, _ := fs.Sub(web.Dist, "dist")
	files := http.FileServerFS(dist)
	index, _ := fs.ReadFile(dist, "index.html")
	// Link previews only load an og:image given as an absolute URL.
	index = bytes.ReplaceAll(index, []byte(`content="/og.png"`), []byte(`content="`+html.EscapeString(publicURL)+`/og.png"`))
	e.NoRoute(func(c *gin.Context) {
		r := c.Request
		// No other site may frame the app, where a click could cancel or retry a job (clickjacking).
		c.Header("Content-Security-Policy", "frame-ancestors 'none'")
		c.Header("X-Frame-Options", "DENY")
		c.Header("X-Content-Type-Options", "nosniff")
		if (r.Method != http.MethodGet && r.Method != http.MethodHead) || strings.HasPrefix(r.URL.Path, "/api/") {
			c.JSON(http.StatusNotFound, gin.H{"message": "not found"})
			return
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if f, err := fs.Stat(dist, name); err == nil && !f.IsDir() {
			if strings.HasPrefix(name, "assets/") {
				c.Header("Cache-Control", "public, max-age=31536000, immutable") // Vite puts a hash in their names
			}
			files.ServeHTTP(c.Writer, r)
			return
		}
		if index == nil {
			c.String(http.StatusServiceUnavailable, "The web app is not built: run `pnpm install && pnpm build` in web/, then build gciwog again.")
			return
		}
		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, "text/html; charset=utf-8", index)
	})
}
