package api

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"gciwog/internal/auth"
	"gciwog/internal/store"
)

func (s *server) deliveryRoutes(g gin.IRouter) {
	g.GET("/deliveries", s.listDeliveries)
	g.GET("/deliveries/:id", s.getDelivery)
}

type Delivery struct {
	ID         int64     `json:"id"`
	ReceivedAt time.Time `json:"received_at"`
	Forge      string    `json:"forge"`
	Repo       string    `json:"repo"`
	Event      string    `json:"event"`
	Ref        string    `json:"ref"`
	Sha        string    `json:"sha"`
	Status     string    `json:"status"`
	PipelineID *int64    `json:"pipeline_id,omitempty"`
	Error      string    `json:"error,omitempty"`
	Headers    string    `json:"headers,omitempty"`
	Payload    string    `json:"payload,omitempty"`
}

func toDelivery(d *store.Delivery, withPayload bool) Delivery {
	out := Delivery{
		ID:         d.ID,
		ReceivedAt: d.ReceivedAt,
		Forge:      d.Forge,
		Repo:       d.Repo,
		Event:      d.Event,
		Ref:        d.Ref,
		Sha:        d.Sha,
		Status:     string(d.Status),
		PipelineID: d.PipelineID,
		Error:      d.Error,
	}
	if withPayload {
		out.Headers = d.Headers
		out.Payload = d.Payload
	}
	return out
}

func (s *server) listDeliveries(c *gin.Context) {
	if !auth.From(c.Request).Admin {
		fail(c, http.StatusForbidden, "admin only")
		return
	}
	var q struct {
		Page
		Forge string `form:"forge"`
		Repo  string `form:"repo"`
	}
	if err := c.ShouldBindQuery(&q); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	ds, total, err := s.store.Deliveries(store.DeliveryFilter{
		Forge: q.Forge, Repo: q.Repo, Page: q.page(),
	})
	if err != nil {
		respond(c, err)
		return
	}
	out := make([]Delivery, len(ds))
	for i, d := range ds {
		out[i] = toDelivery(d, false)
	}
	list(c, out, total)
}

func (s *server) getDelivery(c *gin.Context) {
	if !auth.From(c.Request).Admin {
		fail(c, http.StatusForbidden, "admin only")
		return
	}
	did, ok := id(c)
	if !ok {
		return
	}
	d, err := s.store.Delivery(did)
	if err != nil {
		respond(c, err)
		return
	}
	if d == nil {
		fail(c, http.StatusNotFound, "not found")
		return
	}
	c.JSON(http.StatusOK, toDelivery(d, true))
}
