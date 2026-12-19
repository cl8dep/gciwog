package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"gciwog/internal/auth"
)

func (s *server) userRoutes(g gin.IRouter) {
	g.GET("/user", s.getUser)
}

// getUser godoc
// @Summary Who is signed in
// @Tags    user
// @Produce json
// @Success 200 {object} User
// @Failure 401 {string} string "Sign in first"
// @Router  /user [get]
func (s *server) getUser(c *gin.Context) {
	u := auth.From(c.Request)
	c.JSON(http.StatusOK, User{Login: u.Login, Name: u.Name, Admin: u.Admin, Local: u.Local, ReadOnly: u.ReadOnly, Version: s.version})
}
