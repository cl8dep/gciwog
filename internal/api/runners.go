package api

import (
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
)

// runnerRoutes are for admins. Runner tokens give access to jobs and their clone credentials.
func (s *server) runnerRoutes(g gin.IRouter) {
	g.GET("", s.listRunners)
	g.POST("", s.createRunner)
	g.DELETE("/:id", s.deleteRunner)
}

type NewRunner struct {
	Name        string   `json:"name" binding:"required,max=255"`
	Tags        []string `json:"tags"`
	RunUntagged bool     `json:"run_untagged"`
}

type CreatedRunner struct {
	Runner
	Token string `json:"token"` // Shown only once; gciwog keeps a hash
	URL   string `json:"url"`   // The URL to register the runner with
}

// listRunners godoc
// @Summary List runners
// @Tags    runners
// @Produce json
// @Success 200 {array}  Runner
// @Failure 403 {object} Error "Admins only"
// @Router  /runners [get]
func (s *server) listRunners(c *gin.Context) {
	rs, err := s.ctl.Runners()
	if err != nil {
		respond(c, err)
		return
	}
	running, err := s.store.RunningJobs()
	if err != nil {
		respond(c, err)
		return
	}
	out := []Runner{}
	for _, r := range rs {
		ru := toRunner(r)
		ru.RunningJobs = orEmpty(running[r.ID])
		out = append(out, ru)
	}
	c.JSON(http.StatusOK, out)
}

// createRunner godoc
// @Summary Create a runner
// @Tags    runners
// @Accept  json
// @Produce json
// @Param   runner body     NewRunner true "The runner"
// @Success 201    {object} CreatedRunner
// @Failure 400    {object} Error
// @Failure 403    {object} Error "Admins only"
// @Router  /runners [post]
func (s *server) createRunner(c *gin.Context) {
	var in NewRunner
	if err := c.ShouldBindJSON(&in); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(in.Name)
	var tags []string
	for _, t := range in.Tags {
		if t = strings.TrimSpace(t); t != "" && !slices.Contains(tags, t) {
			tags = append(tags, t)
		}
	}
	switch {
	case name == "":
		fail(c, http.StatusBadRequest, "A runner needs a name.")
		return
	case len(tags) == 0 && !in.RunUntagged:
		fail(c, http.StatusBadRequest, "A runner without tags must run untagged jobs, or it never gets a job.")
		return
	}
	r, token, err := s.ctl.CreateRunner(name, tags, in.RunUntagged)
	if err != nil {
		respond(c, err)
		return
	}
	c.Header("Cache-Control", "no-store") // the body holds the token
	c.JSON(http.StatusCreated, CreatedRunner{Runner: toRunner(&r), Token: token, URL: s.ctl.PublicURL()})
}

// deleteRunner godoc
// @Summary Delete a runner; its token stops working at once
// @Tags    runners
// @Param   id  path int true "Runner ID"
// @Success 204
// @Failure 403 {object} Error "Admins only"
// @Router  /runners/{id} [delete]
func (s *server) deleteRunner(c *gin.Context) {
	rid, ok := id(c)
	if !ok {
		return
	}
	if err := s.ctl.DeleteRunner(rid); err != nil {
		respond(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
