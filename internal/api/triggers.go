package api

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"gciwog/internal/store"
)

func (s *server) triggerRoutes(g gin.IRouter) {
	g.GET("/triggers", s.listTriggers)
	g.POST("/triggers", s.createTrigger)
	g.DELETE("/triggers/:id", s.deleteTrigger)
}

// Trigger is a trigger token of a repository, without the token itself.
type Trigger struct {
	ID          int64      `json:"id"`
	Description string     `json:"description"`
	Created     time.Time  `json:"created"`
	LastUsed    *time.Time `json:"last_used,omitempty"`
}

// CreatedTrigger is a new trigger token; its token is shown only here.
type CreatedTrigger struct {
	Trigger
	Token string `json:"token"`
}

func toTrigger(t *store.TriggerToken) Trigger {
	out := Trigger{ID: t.ID, Description: t.Description, Created: t.Created}
	if !t.LastUsed.IsZero() {
		out.LastUsed = &t.LastUsed
	}
	return out
}

// listTriggers godoc
// @Summary List the trigger tokens of a repository
// @Tags    settings
// @Produce json
// @Param   forge query string true "Forge"
// @Param   org   query string true "Organization"
// @Param   repo  query string true "Repository"
// @Success 200 {array} Trigger
// @Failure 400 {object} Error
// @Failure 403 {object} Error
// @Router  /triggers [get]
func (s *server) listTriggers(c *gin.Context) {
	var q repoQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	ts, err := s.store.TriggerTokens(q.Forge, q.Org, q.Repo)
	if err != nil {
		respond(c, err)
		return
	}
	out := make([]Trigger, len(ts))
	for i, t := range ts {
		out[i] = toTrigger(t)
	}
	c.JSON(http.StatusOK, out)
}

// createTrigger godoc
// @Summary Create a trigger token for a repository
// @Description The token is in the response only; anyone holding it can start pipelines in the repository.
// @Tags    settings
// @Accept  json
// @Produce json
// @Param   forge query string true "Forge"
// @Param   org   query string true "Organization"
// @Param   repo  query string true "Repository"
// @Param   body  body  Trigger true "Only description is read"
// @Success 201 {object} CreatedTrigger
// @Failure 400 {object} Error
// @Failure 403 {object} Error
// @Router  /triggers [post]
func (s *server) createTrigger(c *gin.Context) {
	var q repoQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := s.store.GetRepo(q.Forge, q.Org, q.Repo); err != nil {
		respond(c, err)
		return
	}
	var body Trigger
	if err := c.ShouldBindJSON(&body); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	t, token, err := s.store.CreateTriggerToken(q.Forge, q.Org, q.Repo, strings.TrimSpace(body.Description))
	if err != nil {
		respond(c, err)
		return
	}
	c.JSON(http.StatusCreated, CreatedTrigger{toTrigger(t), token})
}

// deleteTrigger godoc
// @Summary Revoke a trigger token
// @Tags    settings
// @Param   id    path  int    true "Token ID"
// @Param   forge query string true "Forge"
// @Param   org   query string true "Organization"
// @Param   repo  query string true "Repository"
// @Success 204
// @Failure 404 {object} Error
// @Router  /triggers/{id} [delete]
func (s *server) deleteTrigger(c *gin.Context) {
	var q repoQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	n, ok := id(c)
	if !ok {
		return
	}
	if err := s.store.DeleteTriggerToken(n, q.Forge, q.Org, q.Repo); err != nil {
		respond(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// trigger godoc
// @Summary Start a pipeline with a trigger token
// @Description Like GitLab's trigger API. The form fields are token, ref (the default branch when empty), tag (true when
// @Description ref is a tag) and variables[KEY]=value. The pipeline has CI_PIPELINE_SOURCE=trigger. No session is needed;
// @Description the token is read from the body only, so it never reaches a URL log.
// @Tags    pipelines
// @Accept  x-www-form-urlencoded
// @Produce json
// @Param   token     formData string true  "Trigger token of the repository"
// @Param   ref       formData string false "Branch or tag"
// @Param   tag       formData bool   false "ref is a tag"
// @Param   variables formData string false "variables[KEY]=value, repeatable"
// @Success 201 {object} PipelineRef
// @Failure 400 {object} Error
// @Failure 401 {object} Error "Unknown or revoked token"
// @Failure 403 {object} Error "The instance is read-only"
// @Router  /trigger/pipeline [post]
func (s *server) trigger(readOnly bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if readOnly {
			fail(c, http.StatusForbidden, "this instance is read-only")
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
		if err := c.Request.ParseForm(); err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				fail(c, http.StatusRequestEntityTooLarge, "request body too large")
			} else {
				fail(c, http.StatusBadRequest, err.Error())
			}
			return
		}
		token := c.PostForm("token")
		t, err := s.store.TriggerTokenByToken(token)
		switch {
		case err != nil:
			respond(c, err)
			return
		case t == nil || token == "":
			fail(c, http.StatusUnauthorized, "invalid trigger token")
			return
		}
		vars := c.PostFormMap("variables")
		for k := range vars {
			if !checkKey(c, k) {
				return
			}
		}
		tag, _ := strconv.ParseBool(c.PostForm("tag"))
		pid, err := s.ctl.Trigger(t.Forge, t.Org+"/"+t.Repo, c.PostForm("ref"), tag, vars, t.Description)
		if err != nil {
			runFail(c, err)
			return
		}
		if err := s.store.TouchTriggerToken(t.ID); err != nil {
			slog.Warn("trigger token last used: " + err.Error())
		}
		c.JSON(http.StatusCreated, PipelineRef{ID: pid, Repo: t.Org + "/" + t.Repo})
	}
}
