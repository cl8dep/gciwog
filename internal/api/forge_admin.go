package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

func (s *server) forgeRoutes(g gin.IRouter) {
	g.GET("/forges", s.listForges)
	g.GET("/orgs", s.listOrgs)
	g.GET("/orgs/all", s.listAllOrgs)
	g.GET("/repos/all", s.listAllRepos)
	g.POST("/orgs", s.createOrg)
	g.GET("/repos", s.listRepos)
	g.POST("/repos", s.createRepo)
}

type forgeInfo struct {
	ID  string `json:"id"`
	URL string `json:"url,omitempty"`
}

func (s *server) listForges(c *gin.Context) {
	out := make([]forgeInfo, 0, len(s.forgeURLs))
	for id, url := range s.forgeURLs {
		out = append(out, forgeInfo{ID: id, URL: url})
	}
	c.JSON(http.StatusOK, out)
}

func (s *server) createOrg(c *gin.Context) {
	var body struct {
		Forge       string `json:"forge"        binding:"required"`
		Name        string `json:"name"         binding:"required"`
		DisplayName string `json:"display_name"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.CreateOrg(body.Forge, body.Name, body.DisplayName); err != nil {
		respond(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *server) createRepo(c *gin.Context) {
	var body struct {
		Forge string `json:"forge" binding:"required"`
		Org   string `json:"org"   binding:"required"`
		Name  string `json:"name"  binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.CreateRepo(body.Forge, body.Org, body.Name); err != nil {
		respond(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *server) listAllOrgs(c *gin.Context) {
	orgs, err := s.store.ListAllOrgs()
	if err != nil {
		respond(c, err)
		return
	}
	type orgResponse struct {
		ID          int64  `json:"id"`
		Forge       string `json:"forge"`
		Name        string `json:"name"`
		DisplayName string `json:"display_name,omitempty"`
	}
	out := make([]orgResponse, len(orgs))
	for i, o := range orgs {
		out[i] = orgResponse{ID: o.ID, Forge: o.Forge, Name: o.Name, DisplayName: o.DisplayName}
	}
	c.JSON(http.StatusOK, out)
}

func (s *server) listOrgs(c *gin.Context) {
	forge := c.Query("forge")
	if forge == "" {
		fail(c, http.StatusBadRequest, "forge is required")
		return
	}
	orgs, err := s.store.ListOrgs(forge)
	if err != nil {
		respond(c, err)
		return
	}
	type orgResponse struct {
		ID          int64  `json:"id"`
		Forge       string `json:"forge"`
		Name        string `json:"name"`
		DisplayName string `json:"display_name,omitempty"`
	}
	out := make([]orgResponse, len(orgs))
	for i, o := range orgs {
		out[i] = orgResponse{ID: o.ID, Forge: o.Forge, Name: o.Name, DisplayName: o.DisplayName}
	}
	c.JSON(http.StatusOK, out)
}

func (s *server) listAllRepos(c *gin.Context) {
	repos, err := s.store.ListAllRepos()
	if err != nil {
		respond(c, err)
		return
	}
	type repoResponse struct {
		ID    int64  `json:"id"`
		Forge string `json:"forge"`
		Org   string `json:"org"`
		Name  string `json:"name"`
	}
	out := make([]repoResponse, len(repos))
	for i, r := range repos {
		out[i] = repoResponse{ID: r.ID, Forge: r.Forge, Org: r.Org, Name: r.Name}
	}
	c.JSON(http.StatusOK, out)
}

func (s *server) listRepos(c *gin.Context) {
	forge := c.Query("forge")
	org := c.Query("org")
	if forge == "" || org == "" {
		fail(c, http.StatusBadRequest, "forge and org are required")
		return
	}
	repos, err := s.store.ListRepos(forge, org)
	if err != nil {
		respond(c, err)
		return
	}
	type repoResponse struct {
		ID    int64  `json:"id"`
		Forge string `json:"forge"`
		Org   string `json:"org"`
		Name  string `json:"name"`
	}
	out := make([]repoResponse, len(repos))
	for i, r := range repos {
		out[i] = repoResponse{ID: r.ID, Forge: r.Forge, Org: r.Org, Name: r.Name}
	}
	c.JSON(http.StatusOK, out)
}
