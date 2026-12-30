package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"gciwog/internal/auth"
	"gciwog/internal/coordinator/reports"
	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
	"gciwog/internal/store"
)

// ansiRed matches ANSI escape codes that set foreground color to red (31) or bright red (91).
var ansiRed = regexp.MustCompile(`\x1b\[(?:\d+;)*(?:31|91)m`)

// traceLimit bounds one read of a log, so a huge log is fetched in parts.
const traceLimit = 1 << 20

func (s *server) jobRoutes(g gin.IRouter) {
	g.GET("/jobs", s.listJobs)
	g.GET("/jobs/:id", s.getJob)
	g.GET("/jobs/:id/trace", s.getTrace)
	g.GET("/jobs/:id/trace/raw", s.getRawTrace)
	g.GET("/jobs/:id/trace/failures", s.getTraceFailures)
	g.GET("/jobs/:id/trace/stream", s.streamTrace)
	g.GET("/jobs/:id/artifacts/:type", s.getArtifact)
	g.GET("/jobs/:id/report/:type", s.getReport)
	g.POST("/jobs/:id/play", s.playJob)
	g.POST("/jobs/:id/retry", s.retryJob)
	g.POST("/jobs/:id/cancel", s.cancelJob)
}

type listJobsQuery struct {
	Page
	Scope string `form:"scope,default=all" binding:"oneof=all pending scheduled running finished"`
}

// listJobs godoc
// @Summary List jobs, newest first
// @Tags    jobs
// @Produce json
// @Param   page     query int    false "Page, from 1"   default(1) minimum(1)
// @Param   per_page query int    false "Items per page" default(20) minimum(1) maximum(100)
// @Param   scope    query string false "Which jobs" default(all) Enums(all, pending, scheduled, running, finished)
// @Success 200 {array}  JobListItem
// @Header  200 {integer} X-Total "How many jobs match, across pages"
// @Failure 400 {object} Error
// @Router  /jobs [get]
func (s *server) listJobs(c *gin.Context) {
	var q listJobsQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	js, total, err := s.store.Jobs(store.JobFilter{
		Repos: auth.From(c.Request).Repos(), Scope: strings.TrimPrefix(q.Scope, "all"), Page: q.page(),
	})
	if err != nil {
		respond(c, err)
		return
	}
	out := make([]JobListItem, 0, len(js))
	who := auth.From(c.Request)
	for _, j := range js {
		out = append(out, JobListItem{Job: toJob(j, nil), Pipeline: s.toPipeline(j.Pipeline), CanWrite: who.Can(j.Pipeline.Event.Repo, forge.Write)})
	}
	list(c, out, total)
}

// getJob godoc
// @Summary Get a job
// @Tags    jobs
// @Produce json
// @Param   id  path     int true "Job ID"
// @Success 200 {object} JobDetail
// @Failure 404 {object} Error
// @Router  /jobs/{id} [get]
func (s *server) getJob(c *gin.Context) {
	jid, ok := id(c)
	if !ok {
		return
	}
	j, err := s.job(c, jid, forge.Read)
	if err != nil {
		respond(c, err)
		return
	}
	p := j.Pipeline
	down, err := s.downstream(c, []int64{j.ID})
	if err != nil {
		respond(c, err)
		return
	}
	out := JobDetail{
		Job: toJob(j, down), ExitCode: j.ExitCode, Attempt: j.Attempt, Tags: orEmpty(j.Tags), Environment: j.Spec.Environment,
		Artifacts: []Artifact{}, LogExpired: j.LogExpired, Pipeline: s.toPipeline(p), StageJobs: []Job{},
		CanWrite: auth.From(c.Request).Can(p.Event.Repo, forge.Write),
	}
	if j.Started.IsZero() {
		out.Queued = took(p.Created, j.Finished)
	} else {
		out.Queued = j.Started.Sub(p.Created).Seconds()
	}
	for _, a := range j.Artifacts {
		out.Artifacts = append(out.Artifacts, Artifact{Type: a.Type, Filename: a.Filename, Size: a.Size, ExpireAt: timePtr(a.ExpireAt)})
	}
	if j.RunnerID != 0 {
		out.Runner = &Runner{ID: j.RunnerID, Name: "deleted"}
		rs, _ := s.ctl.Runners() // the job still shows without its runner's name
		for _, r := range rs {
			if r.ID == j.RunnerID {
				out.Runner.Name = r.Name
			}
		}
	}
	for _, o := range p.Current() {
		if o.Stage == j.Stage {
			out.StageJobs = append(out.StageJobs, toJob(o, nil))
		}
	}
	if latest := p.Job(j.Name); j.Retried && latest != nil {
		out.LatestID = latest.ID
	}
	c.JSON(http.StatusOK, out)
}

type traceQuery struct {
	Offset int `form:"offset"`
}

// getTrace godoc
// @Summary     Read a job's log from an offset
// @Description Returns up to 1 MiB of the log from offset. A negative offset reads that many bytes from the end.
// @Description Call again from size to follow a running job.
// @Tags        jobs
// @Produce     json
// @Param       id     path  int true  "Job ID"
// @Param       offset query int false "Where to start, in bytes; negative counts from the end"
// @Success     200 {object} Trace
// @Failure     404 {object} Error
// @Router      /jobs/{id}/trace [get]
func (s *server) getTrace(c *gin.Context) {
	jid, ok := id(c)
	if !ok {
		return
	}
	var q traceQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	j, err := s.job(c, jid, forge.Read)
	if err != nil {
		respond(c, err)
		return
	}
	offset := q.Offset
	if offset < 0 {
		size, err := s.store.TraceSize(j.ID)
		if err != nil {
			respond(c, err)
			return
		}
		offset = max(0, size+offset)
	}
	data, start, size, err := s.store.Trace(j.ID, offset, traceLimit)
	if err != nil {
		respond(c, err)
		return
	}
	c.JSON(http.StatusOK, Trace{Offset: start, Size: size, Next: start + len(data), Content: string(data), Complete: !pipeline.Active(j.State)})
}

// getRawTrace serves the full job log as plain text (raw terminal output).
func (s *server) getRawTrace(c *gin.Context) {
	jid, ok := id(c)
	if !ok {
		return
	}
	j, err := s.job(c, jid, forge.Read)
	if err != nil {
		respond(c, err)
		return
	}
	const rawLimit = 50 << 20 // 50 MiB hard cap
	const downloadThreshold = 20 << 20
	data, _, size, err := s.store.Trace(j.ID, 0, rawLimit)
	if err != nil {
		respond(c, err)
		return
	}
	if size > downloadThreshold {
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="job-%d.log"`, j.ID))
	}
	c.Data(http.StatusOK, "text/plain; charset=utf-8", data)
}

// getTraceFailures scans the full log and returns byte offsets of lines containing
// red ANSI sequences (failed steps). The client uses these to navigate failures
// even when the log window has not loaded those chunks yet.
func (s *server) getTraceFailures(c *gin.Context) {
	jid, ok := id(c)
	if !ok {
		return
	}
	j, err := s.job(c, jid, forge.Read)
	if err != nil {
		respond(c, err)
		return
	}
	var offsets []int
	pos := 0
	for {
		data, start, size, err := s.store.Trace(j.ID, pos, traceLimit)
		if err != nil {
			respond(c, err)
			return
		}
		if len(data) == 0 {
			break
		}
		linePos := start
		for _, line := range bytes.Split(data, []byte("\n")) {
			if ansiRed.Match(line) {
				offsets = append(offsets, linePos)
			}
			linePos += len(line) + 1
		}
		pos = start + len(data)
		if pos >= size {
			break
		}
	}
	if offsets == nil {
		offsets = []int{}
	}
	c.JSON(http.StatusOK, offsets)
}

// getArtifact godoc
// @Summary Download a job's artifact
// @Tags    jobs
// @Produce octet-stream
// @Param   id   path int    true "Job ID"
// @Param   type path string true "archive, or a report type such as junit"
// @Success 200 {file} file
// @Failure 404 {string} string
// @Router  /jobs/{id}/artifacts/{type} [get]
func (s *server) getArtifact(c *gin.Context) {
	jid, ok := id(c)
	if !ok {
		return
	}
	if _, err := s.job(c, jid, forge.Read); err != nil {
		respond(c, err)
		return
	}
	s.ctl.ServeArtifact(c.Writer, c.Request, jid, c.Param("type"))
}

// playJob godoc
// @Summary Start a manual job, or a scheduled one ahead of its time
// @Tags    jobs
// @Param   id  path int true "Job ID"
// @Success 204
// @Failure 403 {object} Error "Needs write access to the repository"
// @Failure 404 {object} Error
// @Failure 409 {object} Error "The job is not manual or scheduled"
// @Router  /jobs/{id}/play [post]
func (s *server) playJob(c *gin.Context) { s.actAs(c, s.ctl.Play) }

// retryJob godoc
// @Summary Run a finished job again
// @Tags    jobs
// @Param   id  path int true "Job ID"
// @Success 204
// @Failure 403 {object} Error "Needs write access to the repository"
// @Failure 404 {object} Error
// @Failure 409 {object} Error "The job cannot be retried"
// @Router  /jobs/{id}/retry [post]
func (s *server) retryJob(c *gin.Context) { s.actAs(c, s.ctl.Retry) }

// cancelJob godoc
// @Summary Cancel a pending, scheduled or running job
// @Tags    jobs
// @Param   id  path int true "Job ID"
// @Success 204
// @Failure 403 {object} Error "Needs write access to the repository"
// @Failure 404 {object} Error
// @Failure 409 {object} Error "The job is not running"
// @Router  /jobs/{id}/cancel [post]
func (s *server) cancelJob(c *gin.Context) { s.act(c, s.ctl.Cancel) }

func (s *server) getReport(c *gin.Context) {
	jid, ok := id(c)
	if !ok {
		return
	}
	j, err := s.job(c, jid, forge.Read)
	if err != nil {
		respond(c, err)
		return
	}
	typ := c.Param("type")
	data, err := s.store.Report(jid, typ)
	if err != nil {
		respond(c, err)
		return
	}
	if data == nil {
		respond(c, errNotFound)
		return
	}
	if typ == "requirements" {
		data = s.withDeclared(j, data)
	}
	c.Data(http.StatusOK, "application/json", data)
}

// withDeclared adds the repository's declared requirements to the report. Without a valid
// requirements.yaml the report is served as it is.
func (s *server) withDeclared(j *pipeline.Job, report []byte) []byte {
	p := j.Pipeline
	src, err := s.ctl.ReadFile(p.ForgeName, p.Event, reports.DeclaredPath)
	if err != nil {
		if !errors.Is(err, forge.ErrNotFound) {
			slog.Warn(fmt.Sprintf("%s@%.8s: reading %s: %v", p.Event.Repo, p.Event.Sha, reports.DeclaredPath, err))
		}
		return report
	}
	declared, err := reports.ParseDeclared(src)
	if err != nil {
		slog.Warn(fmt.Sprintf("%s@%.8s: ignoring invalid %s: %v", p.Event.Repo, p.Event.Sha, reports.DeclaredPath, err))
		return report
	}
	merged, err := reports.MergeDeclared(report, declared)
	if err != nil {
		return report
	}
	return merged
}

// streamTrace streams a job's log as Server-Sent Events.
// Each event carries {"offset":<int>,"chunk":"<base64>"}.
// A final "done" event signals the job has ended.
func (s *server) streamTrace(c *gin.Context) {
	jid, ok := id(c)
	if !ok {
		return
	}
	j, err := s.job(c, jid, forge.Read)
	if err != nil {
		respond(c, err)
		return
	}

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		fail(c, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("X-Accel-Buffering", "no")
	c.Writer.WriteHeader(http.StatusOK)

	// sseChunk encodes one chunk as a data event.
	sseChunk := func(offset int, data []byte) {
		b, _ := json.Marshal(map[string]any{"offset": offset, "chunk": base64.StdEncoding.EncodeToString(data)})
		fmt.Fprintf(c.Writer, "data: %s\n\n", b)
		flusher.Flush()
	}
	sseDone := func() {
		fmt.Fprintf(c.Writer, "event: done\ndata: {}\n\n")
		flusher.Flush()
	}

	// If the job is already finished, stream existing log and return.
	if !pipeline.Active(j.State) {
		pos := 0
		for {
			data, start, size, err := s.store.Trace(j.ID, pos, traceLimit)
			if err != nil || len(data) == 0 {
				break
			}
			sseChunk(start, data)
			pos = start + len(data)
			if pos >= size {
				break
			}
		}
		sseDone()
		return
	}

	// Subscribe before reading existing data to avoid missing new chunks.
	notify, cancel := s.ctl.SubscribeTrace(jid)
	defer cancel()

	// Stream all existing log data.
	pos := 0
	for {
		data, start, size, err := s.store.Trace(j.ID, pos, traceLimit)
		if err != nil || len(data) == 0 {
			break
		}
		sseChunk(start, data)
		pos = start + len(data)
		if pos >= size {
			break
		}
	}

	ctx := c.Request.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-notify:
			if !ok {
				// Job ended: stream any remaining data then send done.
				data, start, _, err := s.store.Trace(j.ID, pos, traceLimit)
				if err == nil && len(data) > 0 {
					sseChunk(start, data)
				}
				sseDone()
				return
			}
			// New data: fetch from last known position.
			data, start, size, err := s.store.Trace(j.ID, pos, traceLimit)
			if err == nil && len(data) > 0 {
				sseChunk(start, data)
				pos = start + len(data)
				_ = size
			}
		}
	}
}

// act runs a job action, which needs write access to the job's repository.
func (s *server) act(c *gin.Context, do func(int64) error) {
	s.actAs(c, func(id int64, _ *forge.Author) error { return do(id) })
}

// actAs is act for actions that start a job, which then runs with the access of whoever asked: their login on
// the forge of the pipeline, or nil when nobody signed in (local mode).
func (s *server) actAs(c *gin.Context, do func(int64, *forge.Author) error) {
	jid, ok := id(c)
	if !ok {
		return
	}
	j, err := s.job(c, jid, forge.Write)
	if err != nil {
		respond(c, err)
		return
	}
	var actor *forge.Author
	if u := auth.From(c.Request); u.Forge != "" {
		actor = &forge.Author{Name: u.Name}
		if u.Forge == j.Pipeline.ForgeName {
			actor.Login = u.Login
		}
	}
	if err := do(jid, actor); err != nil {
		fail(c, http.StatusConflict, err.Error())
		return
	}
	c.Status(http.StatusNoContent)
}
