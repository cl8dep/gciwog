package api

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"gciwog/internal/auth"
	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
	"gciwog/internal/store"
)

func (s *server) pipelineRoutes(g gin.IRouter) {
	g.GET("/pipelines", s.listPipelines)
	g.GET("/pipelines/:id", s.getPipeline)
	g.GET("/pipelines/:id/report/:type", s.getPipelineReport)
	g.POST("/pipelines/:id/cancel", s.cancelPipeline)
	g.POST("/pipelines/:id/approve", s.approvePipeline)
}

type listPipelinesQuery struct {
	Page
	Scope string `form:"scope,default=all" binding:"oneof=all finished branches tags"`
}

// listPipelines godoc
// @Summary List pipelines, newest first
// @Tags    pipelines
// @Produce json
// @Param   page     query int    false "Page, from 1"   default(1) minimum(1)
// @Param   per_page query int    false "Items per page" default(20) minimum(1) maximum(100)
// @Param   scope    query string false "Which pipelines" default(all) Enums(all, finished, branches, tags)
// @Success 200 {array}  Pipeline
// @Header  200 {integer} X-Total "How many pipelines match, across pages"
// @Failure 400 {object} Error
// @Router  /pipelines [get]
func (s *server) listPipelines(c *gin.Context) {
	var q listPipelinesQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	ps, total, err := s.store.Pipelines(store.PipelineFilter{
		Repos: auth.From(c.Request).Repos(), Scope: strings.TrimPrefix(q.Scope, "all"), Page: q.page(),
	})
	if err != nil {
		respond(c, err)
		return
	}
	out := make([]Pipeline, 0, len(ps))
	for _, p := range ps {
		out = append(out, s.toPipeline(p))
	}
	list(c, out, total)
}

// getPipeline godoc
// @Summary Get a pipeline with its jobs
// @Tags    pipelines
// @Produce json
// @Param   id  path     int true "Pipeline ID"
// @Success 200 {object} PipelineDetail
// @Failure 404 {object} Error
// @Router  /pipelines/{id} [get]
func (s *server) getPipeline(c *gin.Context) {
	pid, ok := id(c)
	if !ok {
		return
	}
	p, err := s.pipeline(c, pid, forge.Read)
	if err != nil {
		respond(c, err)
		return
	}
	var triggers []int64
	for _, j := range p.Jobs {
		if j.Spec.Trigger != nil {
			triggers = append(triggers, j.ID)
		}
	}
	down, err := s.downstream(c, triggers)
	if err != nil {
		respond(c, err)
		return
	}
	out := PipelineDetail{Pipeline: s.toPipeline(p), Jobs: []Job{}, Artifacts: []PipelineArtifact{}, CanWrite: auth.From(c.Request).Can(p.Event.Repo, forge.Write)}
	for i, st := range p.Stages() {
		for _, j := range st.Jobs {
			out.Stages[i].Jobs = append(out.Stages[i].Jobs, toJob(j, down))
		}
	}
	now := time.Now()
	for _, j := range p.Current() {
		arts := slices.Clone(j.Artifacts)
		slices.SortStableFunc(arts, func(a, b pipeline.Artifact) int {
			return cmp.Compare(archiveFirst(a), archiveFirst(b))
		})
		for _, a := range arts {
			if !a.ExpireAt.IsZero() && !a.ExpireAt.After(now) {
				continue
			}
			out.Artifacts = append(out.Artifacts, PipelineArtifact{JobID: j.ID, Artifact: Artifact{Type: a.Type, Filename: a.Filename, Size: a.Size, ExpireAt: timePtr(a.ExpireAt)}})
		}
	}
	for _, j := range slices.Backward(p.Jobs) {
		out.Jobs = append(out.Jobs, toJob(j, down))
	}
	if p.ParentJob != 0 {
		up, err := s.store.Job(p.ParentJob)
		if err != nil {
			respond(c, err)
			return
		}
		if up != nil && auth.From(c.Request).Can(up.Pipeline.Event.Repo, forge.Read) {
			out.Upstream = &PipelineRef{ID: up.Pipeline.ID, Repo: up.Pipeline.Event.Repo, Status: up.Pipeline.Status()}
		}
	}
	c.JSON(http.StatusOK, out)
}

func (s *server) getPipelineReport(c *gin.Context) {
	pid, ok := id(c)
	if !ok {
		return
	}
	if _, err := s.pipeline(c, pid, forge.Read); err != nil {
		respond(c, err)
		return
	}
	typ := c.Param("type")
	reports, err := s.store.PipelineReports(pid, typ)
	if err != nil {
		respond(c, err)
		return
	}
	c.JSON(http.StatusOK, reports)
}

// cancelPipeline godoc
// @Summary Cancel a pipeline's running, scheduled and pending jobs
// @Tags    pipelines
// @Param   id  path int true "Pipeline ID"
// @Success 204
// @Failure 403 {object} Error "Needs write access to the repository"
// @Failure 404 {object} Error
// @Failure 409 {object} Error "The pipeline is not running"
// @Router  /pipelines/{id}/cancel [post]
func (s *server) cancelPipeline(c *gin.Context) {
	pid, ok := id(c)
	if !ok {
		return
	}
	if _, err := s.pipeline(c, pid, forge.Write); err != nil {
		respond(c, err)
		return
	}
	if err := s.ctl.CancelPipeline(pid); err != nil {
		fail(c, http.StatusConflict, err.Error())
		return
	}
	c.Status(http.StatusNoContent)
}

// approvePipeline godoc
// @Summary Run a pipeline from a fork that waits for approval
// @Description Reads the fork's .gitlab-ci.yml and starts its jobs, with the admin's variables and secrets. Needs write access.
// @Tags    pipelines
// @Param   id path int true "Pipeline ID"
// @Success 204
// @Failure 403 {object} Error
// @Failure 404 {object} Error
// @Failure 409 {object} Error "The pipeline is not waiting for approval"
// @Router  /pipelines/{id}/approve [post]
func (s *server) approvePipeline(c *gin.Context) {
	pid, ok := id(c)
	if !ok {
		return
	}
	if _, err := s.pipeline(c, pid, forge.Write); err != nil {
		respond(c, err)
		return
	}
	if err := s.ctl.Approve(pid); err != nil {
		fail(c, http.StatusConflict, err.Error())
		return
	}
	c.Status(http.StatusNoContent)
}

// downstream maps each of the trigger jobs to the pipeline it started, when the user may read that
// pipeline's repository: a trigger can start one in a repository they cannot see.
func (s *server) downstream(c *gin.Context, jobIDs []int64) (map[int64]*pipeline.Pipeline, error) {
	ps, err := s.store.Downstream(jobIDs)
	u := auth.From(c.Request)
	m := map[int64]*pipeline.Pipeline{}
	for _, p := range ps {
		if u.Can(p.Event.Repo, forge.Read) {
			m[p.ParentJob] = p
		}
	}
	return m, err
}

// archiveFirst is 0 for the archive, so it sorts before the reports.
func archiveFirst(a pipeline.Artifact) int {
	if a.Type == "archive" {
		return 0
	}
	return 1
}
