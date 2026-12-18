package api

import (
	"net/http"

	"gciwog/internal/store"
	"github.com/gin-gonic/gin"
)

type environmentResponse struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (s *server) environmentRoutes(g gin.IRouter) {
	g.GET("/environments", s.listEnvironments)
	g.POST("/environments", s.createEnvironment)
	g.PUT("/environments/:id", s.updateEnvironment)
	g.DELETE("/environments/:id", s.deleteEnvironment)
}

type repoQuery struct {
	Forge string `form:"forge" binding:"required"`
	Org   string `form:"org" binding:"required"`
	Repo  string `form:"repo" binding:"required"`
}

func (s *server) listEnvironments(c *gin.Context) {
	var q repoQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	envs, err := s.store.ListEnvironments(q.Forge, q.Org, q.Repo)
	if err != nil {
		respond(c, err)
		return
	}
	out := make([]environmentResponse, len(envs))
	for i, e := range envs {
		out[i] = environmentResponse{ID: e.ID, Name: e.Name, Description: e.Description}
	}
	c.JSON(http.StatusOK, out)
}

func (s *server) createEnvironment(c *gin.Context) {
	var q repoQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	var body struct {
		Name        string `json:"name" binding:"required"`
		Description string `json:"description"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	e := &store.Environment{Forge: q.Forge, Org: q.Org, Repo: q.Repo, Name: body.Name, Description: body.Description}
	if err := s.store.CreateEnvironment(e); err != nil {
		respond(c, err)
		return
	}
	c.JSON(http.StatusCreated, environmentResponse{ID: e.ID, Name: e.Name, Description: e.Description})
}

func (s *server) updateEnvironment(c *gin.Context) {
	eid, ok := id(c)
	if !ok {
		return
	}
	var body struct {
		Description string `json:"description"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.UpdateEnvironment(eid, body.Description); err != nil {
		respond(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *server) deleteEnvironment(c *gin.Context) {
	eid, ok := id(c)
	if !ok {
		return
	}
	if err := s.store.DeleteEnvironment(eid); err != nil {
		respond(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// validEnv rejects a scoped var/secret whose env is not a defined environment of its repo.
func (s *server) validEnv(c *gin.Context, forge, org, repo, env string) bool {
	if env == "" {
		return true
	}
	if repo == "" {
		fail(c, http.StatusBadRequest, "environment scope is only allowed on repository variables")
		return false
	}
	ok, err := s.store.EnvironmentExists(forge, org, repo, env)
	if err != nil {
		respond(c, err)
		return false
	}
	if !ok {
		fail(c, http.StatusBadRequest, "environment "+env+" is not defined for this repository")
		return false
	}
	return true
}
