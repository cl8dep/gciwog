// Package api serves gciwog's JSON API under /api/v1, which the web UI uses. It reads from the store,
// so lists are paged from the database, and acts through the coordinator.
//
// The Swagger 2.0 spec in docs/ is generated from the annotations on each handler: run
// `go generate ./internal/api` after changing one.
package api

//go:generate go tool swag init --generalInfo api.go --dir . --output docs --outputTypes go --parseInternal

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"gciwog/internal/api/docs"
	"gciwog/internal/auth"
	"gciwog/internal/coordinator"
	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
	"gciwog/internal/store"
)

// @title       gciwog API
// @version     1
// @description The API behind gciwog's web UI. Requests need a session cookie, except in local mode.
// @BasePath    /api/v1

// Control is what the API asks the coordinator to do.
type Control interface {
	Play(id int64, actor *forge.Author) error
	Retry(id int64, actor *forge.Author) error
	Cancel(id int64) error
	CancelPipeline(id int64) error
	Approve(id int64) error
	Runners() ([]*store.Runner, error)
	CreateRunner(name string, tags []string, runUntagged bool) (store.Runner, string, error)
	DeleteRunner(id int64) error
	ReadFile(forgeName string, ev forge.Event, path string) ([]byte, error)
	RunForm(forge, repo, ref string, tag bool) ([]pipeline.FormVar, error)
	RunPipeline(forge, repo, ref string, tag bool, vars map[string]string, author *forge.Author) (int64, error)
	Trigger(forge, repo, ref string, tag bool, vars map[string]string, token string) (int64, error)
	PublicURL() string
	ServeArtifact(w http.ResponseWriter, r *http.Request, id int64, typ string)
	// SubscribeTrace returns a channel signaled on new log data for jobID, closed when the job ends.
	SubscribeTrace(jobID int64) (<-chan struct{}, func())
	// SubscribeEvents returns a channel of coordinator events and a cancel func.
	SubscribeEvents() (<-chan coordinator.Event, func())
}

type server struct {
	store     *store.Store
	ctl       Control
	version   string
	forgeURLs map[string]string // forge name -> base URL (empty string for forges with no URL, e.g. GitHub)
}

// Routes mounts the API on rt, behind sign in.
func Routes(rt gin.IRouter, st *store.Store, ctl Control, a *auth.Auth, forgeURLs map[string]string, version string) {
	s := &server{store: st, ctl: ctl, forgeURLs: forgeURLs, version: version}
	g := rt.Group("/api/v1", a.API)
	g.GET("/swagger.json", func(c *gin.Context) { c.Data(http.StatusOK, "application/json", []byte(docs.SwaggerInfo.ReadDoc())) })
	s.userRoutes(g)
	s.pipelineRoutes(g)
	s.runRoutes(g)
	s.triggerRoutes(g.Group("/", admin))
	rt.POST("/api/v1/trigger/pipeline", s.trigger(a.ReadOnly))
	s.jobRoutes(g)
	s.deliveryRoutes(g)
	s.serverLogRoutes(g)
	s.forgeRoutes(g.Group("/", admin))
	s.scopeRoutes(g.Group("/", admin))
	s.environmentRoutes(g.Group("/", admin))
	s.forkPolicyRoutes(g.Group("/", admin))
	s.runnerRoutes(g.Group("/runners", admin))
	g.GET("/events", s.streamEvents)
}

// Error is the body of every error response.
type Error struct {
	Message string `json:"message"`
}

func fail(c *gin.Context, status int, msg string) {
	c.AbortWithStatusJSON(status, Error{msg})
}

// statusError carries the HTTP status an error should answer with.
type statusError struct {
	status int
	msg    string
}

func (e statusError) Error() string { return e.msg }

var errNotFound = statusError{http.StatusNotFound, "not found"}

// respond answers err: its status when it has one, 500 otherwise.
func respond(c *gin.Context, err error) {
	var se statusError
	switch {
	case errors.As(err, &se):
		fail(c, se.status, se.msg)
	case errors.Is(err, store.ErrNotFound):
		fail(c, http.StatusNotFound, "not found")
	case errors.Is(err, store.ErrDuplicate):
		fail(c, http.StatusConflict, "already exists")
	case errors.Is(err, store.ErrEnvironmentInUse):
		fail(c, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrNoSecretKey):
		fail(c, http.StatusBadRequest, err.Error())
	default:
		fail(c, http.StatusInternalServerError, err.Error())
	}
}

// Page selects a page of a list.
type Page struct {
	Page    int `form:"page,default=1" binding:"min=1"`
	PerPage int `form:"per_page,default=20" binding:"min=1,max=100"`
}

func (p Page) page() store.Page {
	return store.Page{Limit: p.PerPage, Offset: (p.Page - 1) * p.PerPage}
}

// list answers a page of items with the total count in X-Total.
func list[T any](c *gin.Context, items []T, total int64) {
	c.Header("X-Total", strconv.FormatInt(total, 10))
	c.JSON(http.StatusOK, items)
}

func id(c *gin.Context) (int64, bool) {
	n, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusNotFound, "not found")
		return 0, false
	}
	return n, true
}

// pipeline loads a pipeline the user may access with need. One they cannot read is not found,
// so its existence does not leak.
func (s *server) pipeline(c *gin.Context, id int64, need forge.Access) (*pipeline.Pipeline, error) {
	p, err := s.store.Pipeline(id)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, errNotFound
	}
	return p, allowed(c, p.Event.Repo, need)
}

func (s *server) job(c *gin.Context, id int64, need forge.Access) (*pipeline.Job, error) {
	j, err := s.store.Job(id)
	if err != nil {
		return nil, err
	}
	if j == nil {
		return nil, errNotFound
	}
	return j, allowed(c, j.Pipeline.Event.Repo, need)
}

func allowed(c *gin.Context, repo string, need forge.Access) error {
	u := auth.From(c.Request)
	switch {
	case !u.Can(repo, forge.Read):
		return errNotFound
	case !u.Can(repo, need):
		return statusError{http.StatusForbidden, "you need write access to the repository"}
	}
	return nil
}

func admin(c *gin.Context) {
	if !auth.From(c.Request).Admin {
		fail(c, http.StatusForbidden, "only admins manage runners")
	}
}
