package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"gciwog/internal/auth"
	"gciwog/internal/coordinator"
	"gciwog/internal/forge"
)

func (s *server) runRoutes(g gin.IRouter) {
	g.GET("/run/repos", s.runRepos)
	g.GET("/run/variables", s.runVariables)
	g.POST("/pipelines", s.runPipeline)
}

// RunRepo is a repository the user may start pipelines in.
type RunRepo struct {
	Forge string `json:"forge"`
	Repo  string `json:"repo"` // owner/name
}

// runRepos godoc
// @Summary List the repositories the user can run pipelines in
// @Tags    pipelines
// @Produce json
// @Success 200 {array} RunRepo
// @Router  /run/repos [get]
func (s *server) runRepos(c *gin.Context) {
	repos, err := s.store.ListAllRepos()
	if err != nil {
		respond(c, err)
		return
	}
	u := auth.From(c.Request)
	out := []RunRepo{}
	for _, r := range repos {
		if path := r.Org + "/" + r.Name; u.Can(path, forge.Write) {
			out = append(out, RunRepo{Forge: r.Forge, Repo: path})
		}
	}
	c.JSON(http.StatusOK, out)
}

type runQuery struct {
	Forge string `form:"forge" json:"forge" binding:"required"`
	Repo  string `form:"repo" json:"repo" binding:"required"`
	Ref   string `form:"ref" json:"ref"` // empty: the default branch
	Tag   bool   `form:"tag" json:"tag"`
}

// runAllowed checks that the user can write to q.Repo.
func (s *server) runAllowed(c *gin.Context, q runQuery) bool {
	if !auth.From(c.Request).Can(q.Repo, forge.Write) {
		fail(c, http.StatusForbidden, "you need write access to the repository")
		return false
	}
	return true
}

func runFail(c *gin.Context, err error) {
	if errors.Is(err, coordinator.ErrBadRun) {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	respond(c, err)
}

// runVariables godoc
// @Summary Get the variables the run pipeline form prefills
// @Description The top-level variables of .gitlab-ci.yml at ref that have a description, with their options.
// @Tags    pipelines
// @Produce json
// @Param   forge query string true  "Forge"
// @Param   repo  query string true  "owner/name"
// @Param   ref   query string false "Branch or tag; empty: the default branch"
// @Param   tag   query bool   false "ref is a tag"
// @Success 200 {array} RunVariable
// @Failure 400 {object} Error
// @Failure 403 {object} Error "Needs write access to the repository"
// @Router  /run/variables [get]
func (s *server) runVariables(c *gin.Context) {
	var q runQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if !s.runAllowed(c, q) {
		return
	}
	vs, err := s.ctl.RunForm(q.Forge, q.Repo, q.Ref, q.Tag)
	if err != nil {
		runFail(c, err)
		return
	}
	out := make([]RunVariable, len(vs))
	for i, v := range vs {
		out[i] = RunVariable{Key: v.Key, Value: v.Value, Description: v.Description, Options: v.Options}
	}
	c.JSON(http.StatusOK, out)
}

// RunVariable is a variable the run pipeline form prefills.
type RunVariable struct {
	Key         string   `json:"key"`
	Value       string   `json:"value"`
	Description string   `json:"description,omitempty"`
	Options     []string `json:"options,omitempty"` // the allowed values, when the file lists them
}

// RunRequest starts a pipeline by hand.
type RunRequest struct {
	runQuery
	Variables []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	} `json:"variables"`
}

// runPipeline godoc
// @Summary Run a pipeline by hand
// @Description Starts a pipeline for a branch or tag with CI_PIPELINE_SOURCE=web. Its variables override
// @Description the file's and the admin-defined ones.
// @Tags    pipelines
// @Accept  json
// @Produce json
// @Param   body body RunRequest true "What to run"
// @Success 201 {object} PipelineRef
// @Failure 400 {object} Error
// @Failure 403 {object} Error "Needs write access to the repository"
// @Router  /pipelines [post]
func (s *server) runPipeline(c *gin.Context) {
	var req RunRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if !s.runAllowed(c, req.runQuery) {
		return
	}
	vars := map[string]string{}
	for _, v := range req.Variables {
		if !checkKey(c, v.Key) {
			return
		}
		if _, dup := vars[v.Key]; dup {
			fail(c, http.StatusBadRequest, "variable "+v.Key+" is set twice")
			return
		}
		vars[v.Key] = v.Value
	}
	u := auth.From(c.Request)
	var author *forge.Author
	if u.Login != "" {
		name := u.Name
		if name == "" {
			name = u.Login
		}
		author = &forge.Author{Name: name}
		// The login only counts on the forge it belongs to; the access decision looks it up there.
		if u.Forge == req.Forge {
			author.Login = u.Login
		}
	}
	pid, err := s.ctl.RunPipeline(req.Forge, req.Repo, req.Ref, req.Tag, vars, author)
	if err != nil {
		runFail(c, err)
		return
	}
	c.JSON(http.StatusCreated, PipelineRef{ID: pid, Repo: req.Repo})
}
