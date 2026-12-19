package ui_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"gciwog/internal/auth"
	"gciwog/internal/ui"
)

func TestServesTheAppForEveryPage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	e := gin.New()
	ui.Routes(e, auth.New(nil, nil, nil, "http://ci"), "https://ci.example.com")
	for path, want := range map[string]int{"/api/v1/nope": 404, "/jobs/7": 200, "/admin/runners/new": 200} {
		w := httptest.NewRecorder()
		e.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code == http.StatusServiceUnavailable && strings.Contains(w.Body.String(), "not built") {
			t.Skip("the web app is not built")
		}
		if w.Code != want || (want == 200 && !strings.Contains(w.Body.String(), `<div id="app">`)) {
			t.Errorf("GET %s: %d %.80s", path, w.Code, w.Body.String())
		}
		if want == 200 && !strings.Contains(w.Body.String(), `<meta property="og:image" content="https://ci.example.com/og.png">`) {
			t.Errorf("GET %s: og:image is not an absolute URL", path)
		}
		if want == 200 && (w.Header().Get("Content-Security-Policy") != "frame-ancestors 'none'" || w.Header().Get("X-Frame-Options") != "DENY") {
			t.Errorf("GET %s can be framed by another site: %v", path, w.Header())
		}
	}
	w := httptest.NewRecorder()
	e.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/jobs/7", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("POST to a page: %d", w.Code)
	}
}
