package api

import (
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"

	"gciwog/internal/store"
)

func (s *server) forkPolicyRoutes(g gin.IRouter) {
	g.GET("/fork-policy", s.getForkPolicy)
	g.PUT("/fork-policy", s.putForkPolicy)
}

// ForkPolicy is what merge requests from forks do in a scope: never, approval or always.
type ForkPolicy struct {
	Policy    string `json:"policy"`    // Set on this scope; empty when it inherits
	Inherited string `json:"inherited"` // What this scope gets from its parents when Policy is empty
}

// getForkPolicy godoc
// @Summary Get the fork policy of a forge, organization or repository
// @Tags    settings
// @Produce json
// @Param   forge query string true  "Forge"
// @Param   org   query string false "Organization"
// @Param   repo  query string false "Repository, with org"
// @Success 200 {object} ForkPolicy
// @Failure 400 {object} Error
// @Failure 403 {object} Error
// @Router  /fork-policy [get]
func (s *server) getForkPolicy(c *gin.Context) {
	q, ok := bindScope(c)
	if !ok {
		return
	}
	own, err := s.store.ForkPolicyOf(q.Forge, q.Org, q.Repo)
	if err != nil {
		respond(c, err)
		return
	}
	inherited := store.ForkNever
	switch {
	case q.Repo != "":
		inherited, err = s.store.EffectiveForkPolicy(q.Forge, q.Org, "") // repo "" asks for the org's chain
	case q.Org != "":
		inherited, err = s.store.EffectiveForkPolicy(q.Forge, "", "")
	}
	if err != nil {
		respond(c, err)
		return
	}
	c.JSON(http.StatusOK, ForkPolicy{Policy: own, Inherited: inherited})
}

// putForkPolicy godoc
// @Summary Set the fork policy of a forge, organization or repository
// @Description An empty policy removes it, so the scope inherits its parent's.
// @Tags    settings
// @Accept  json
// @Param   forge query string     true  "Forge"
// @Param   org   query string     false "Organization"
// @Param   repo  query string     false "Repository, with org"
// @Param   body  body  ForkPolicy true  "Only policy is read"
// @Success 204
// @Failure 400 {object} Error
// @Failure 403 {object} Error
// @Router  /fork-policy [put]
func (s *server) putForkPolicy(c *gin.Context) {
	q, ok := bindScope(c)
	if !ok {
		return
	}
	var body ForkPolicy
	if err := c.ShouldBindJSON(&body); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if body.Policy != "" && !slices.Contains(store.ForkPolicies, body.Policy) {
		fail(c, http.StatusBadRequest, "policy must be never, approval or always, or empty to inherit")
		return
	}
	if err := s.store.SetForkPolicy(q.Forge, q.Org, q.Repo, body.Policy); err != nil {
		respond(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
