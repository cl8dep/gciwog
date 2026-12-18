package api

import (
	"net/http"
	"regexp"
	"strings"

	"gciwog/internal/store"
	"github.com/gin-gonic/gin"
)

type scopeQuery struct {
	Forge string `form:"forge" binding:"required"`
	Org   string `form:"org"`
	Repo  string `form:"repo"`
}

// validKey matches names a POSIX shell can export.
var validKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// bindScope reads the scope query. A repo without its org would match that
// repo name in every org of the forge, so it is rejected.
func bindScope(c *gin.Context) (scopeQuery, bool) {
	var q scopeQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return q, false
	}
	if q.Repo != "" && q.Org == "" {
		fail(c, http.StatusBadRequest, "repo requires org")
		return q, false
	}
	return q, true
}

func checkKey(c *gin.Context, key string) bool {
	if !validKey.MatchString(key) {
		fail(c, http.StatusBadRequest, "key must contain only letters, digits and underscores, and not start with a digit")
		return false
	}
	// CI and CI_* are predefined; overriding them would break the job (e.g. CI_JOB_TOKEN).
	if key == "CI" || strings.HasPrefix(key, "CI_") {
		fail(c, http.StatusBadRequest, "keys CI and CI_* are reserved for predefined variables")
		return false
	}
	return true
}

type scopeVarResponse struct {
	ID    int64  `json:"id"`
	Forge string `json:"forge"`
	Org   string `json:"org"`
	Repo  string `json:"repo"`
	Env   string `json:"env"`
	Key   string `json:"key"`
	Value string `json:"value"`
}

type scopeSecretResponse struct {
	ID    int64  `json:"id"`
	Forge string `json:"forge"`
	Org   string `json:"org"`
	Repo  string `json:"repo"`
	Env   string `json:"env"`
	Key   string `json:"key"`
}

func toVarResponse(v *store.ScopeVar) scopeVarResponse {
	return scopeVarResponse{ID: v.ID, Forge: v.Forge, Org: v.Org, Repo: v.Repo, Env: v.Env, Key: v.Key, Value: v.Value}
}

func toSecretResponse(ss *store.ScopeSecret) scopeSecretResponse {
	return scopeSecretResponse{ID: ss.ID, Forge: ss.Forge, Org: ss.Org, Repo: ss.Repo, Env: ss.Env, Key: ss.Key}
}

func (s *server) scopeRoutes(g gin.IRouter) {
	g.GET("/vars", s.listVars)
	g.POST("/vars", s.createVar)
	g.PUT("/vars/:id", s.updateVar)
	g.DELETE("/vars/:id", s.deleteVar)

	g.GET("/secrets", s.listSecrets)
	g.POST("/secrets", s.createSecret)
	g.PUT("/secrets/:id", s.updateSecret)
	g.DELETE("/secrets/:id", s.deleteSecret)
}

// — Variables —

func (s *server) listVars(c *gin.Context) {
	q, ok := bindScope(c)
	if !ok {
		return
	}
	vars, err := s.store.ListScopeVars(q.Forge, q.Org, q.Repo)
	if err != nil {
		respond(c, err)
		return
	}
	out := make([]scopeVarResponse, len(vars))
	for i, v := range vars {
		out[i] = toVarResponse(v)
	}
	c.JSON(http.StatusOK, out)
}

func (s *server) createVar(c *gin.Context) {
	q, ok := bindScope(c)
	if !ok {
		return
	}
	var body struct {
		Key   string `json:"key" binding:"required"`
		Value string `json:"value"`
		Env   string `json:"env"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if !checkKey(c, body.Key) {
		return
	}
	if !s.validEnv(c, q.Forge, q.Org, q.Repo, body.Env) {
		return
	}
	v := &store.ScopeVar{Forge: q.Forge, Org: q.Org, Repo: q.Repo, Env: body.Env, Key: body.Key, Value: body.Value}
	if err := s.store.CreateScopeVar(v); err != nil {
		respond(c, err)
		return
	}
	c.JSON(http.StatusCreated, toVarResponse(v))
}

func (s *server) updateVar(c *gin.Context) {
	vid, ok := id(c)
	if !ok {
		return
	}
	var body struct {
		Key   string `json:"key" binding:"required"`
		Value string `json:"value"`
		Env   string `json:"env"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if !checkKey(c, body.Key) {
		return
	}
	v, err := s.store.GetScopeVar(vid)
	if err != nil {
		respond(c, err)
		return
	}
	if v == nil {
		fail(c, http.StatusNotFound, "not found")
		return
	}
	if !s.validEnv(c, v.Forge, v.Org, v.Repo, body.Env) {
		return
	}
	if err := s.store.UpdateScopeVar(vid, body.Key, body.Value, body.Env); err != nil {
		respond(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *server) deleteVar(c *gin.Context) {
	vid, ok := id(c)
	if !ok {
		return
	}
	if err := s.store.DeleteScopeVar(vid); err != nil {
		respond(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// — Secrets —

func (s *server) listSecrets(c *gin.Context) {
	q, ok := bindScope(c)
	if !ok {
		return
	}
	secrets, err := s.store.ListScopeSecrets(q.Forge, q.Org, q.Repo)
	if err != nil {
		respond(c, err)
		return
	}
	out := make([]scopeSecretResponse, len(secrets))
	for i, ss := range secrets {
		out[i] = toSecretResponse(ss)
	}
	c.JSON(http.StatusOK, out)
}

func (s *server) createSecret(c *gin.Context) {
	q, ok := bindScope(c)
	if !ok {
		return
	}
	var body struct {
		Key   string `json:"key" binding:"required"`
		Value string `json:"value" binding:"required"`
		Env   string `json:"env"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if !checkKey(c, body.Key) {
		return
	}
	if !s.validEnv(c, q.Forge, q.Org, q.Repo, body.Env) {
		return
	}
	ss := &store.ScopeSecret{Forge: q.Forge, Org: q.Org, Repo: q.Repo, Env: body.Env, Key: body.Key, Value: body.Value}
	if err := s.store.CreateScopeSecret(ss); err != nil {
		respond(c, err)
		return
	}
	c.JSON(http.StatusCreated, toSecretResponse(ss))
}

func (s *server) updateSecret(c *gin.Context) {
	sid, ok := id(c)
	if !ok {
		return
	}
	var body struct {
		Key   string `json:"key" binding:"required"`
		Value string `json:"value"` // blank keeps the stored value
		Env   string `json:"env"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if !checkKey(c, body.Key) {
		return
	}
	ss, err := s.store.GetScopeSecret(sid)
	if err != nil {
		respond(c, err)
		return
	}
	if ss == nil {
		fail(c, http.StatusNotFound, "not found")
		return
	}
	if !s.validEnv(c, ss.Forge, ss.Org, ss.Repo, body.Env) {
		return
	}
	if err := s.store.UpdateScopeSecret(sid, body.Key, body.Value, body.Env); err != nil {
		respond(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *server) deleteSecret(c *gin.Context) {
	sid, ok := id(c)
	if !ok {
		return
	}
	if err := s.store.DeleteScopeSecret(sid); err != nil {
		respond(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
