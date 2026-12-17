package api

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"gciwog/internal/auth"
	"gciwog/internal/store"
)

func (s *server) serverLogRoutes(g gin.IRouter) {
	g.GET("/server-logs", s.listServerLogs)
}

type ServerLogEntry struct {
	ID       int64     `json:"id"`
	LoggedAt time.Time `json:"logged_at"`
	Level    string    `json:"level"`
	Msg      string    `json:"msg"`
	Fields   string    `json:"fields,omitempty"`
}

func toServerLog(l *store.ServerLog) ServerLogEntry {
	return ServerLogEntry{
		ID:       l.ID,
		LoggedAt: l.LoggedAt,
		Level:    l.Level,
		Msg:      l.Msg,
		Fields:   l.Fields,
	}
}

func (s *server) listServerLogs(c *gin.Context) {
	if !auth.From(c.Request).Admin {
		fail(c, http.StatusForbidden, "admin only")
		return
	}
	var q struct {
		Page
		Level string `form:"level"`
		Q     string `form:"q"`
	}
	if err := c.ShouldBindQuery(&q); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	logs, total, err := s.store.ServerLogs(store.ServerLogFilter{
		Level: q.Level,
		Q:     q.Q,
		Page:  q.page(),
	})
	if err != nil {
		respond(c, err)
		return
	}
	out := make([]ServerLogEntry, len(logs))
	for i, l := range logs {
		out[i] = toServerLog(l)
	}
	list(c, out, total)
}
