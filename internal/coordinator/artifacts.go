package coordinator

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"gciwog/internal/coordinator/reports"
	"gciwog/internal/pipeline"
	"github.com/gin-gonic/gin"
)

const (
	maxArtifactSize = 100 << 20           // GitLab's default limit
	defaultExpiry   = 30 * 24 * time.Hour // GitLab's default expire_in
)

var artifactType = regexp.MustCompile(`^[a-z_]+$`)

func (s *Server) artifactsAPI(rt gin.IRouter) {
	// gitlab-runner uploads the archive and each report as multipart/form-data with a "file" part.
	rt.POST("/jobs/:id/artifacts", func(c *gin.Context) {
		w := c.Writer
		r := c.Request
		s.mu.Lock()
		j := s.jobByToken(c)
		if j != nil {
			j.Seen = time.Now()
		}
		s.mu.Unlock()
		if j == nil {
			return
		}
		q := r.URL.Query()
		a := pipeline.Artifact{Type: q.Get("artifact_type"), Format: q.Get("artifact_format"), ExpireAt: time.Now().Add(defaultExpiry)}
		if a.Type == "" {
			a.Type, a.Format = "archive", "zip"
		}
		if !artifactType.MatchString(a.Type) {
			http.Error(w, "bad artifact_type", http.StatusBadRequest)
			return
		}
		switch e := q.Get("expire_in"); e {
		case "":
		case "never":
			a.ExpireAt = time.Time{}
		default:
			secs, err := pipeline.Seconds(e)
			if err != nil {
				http.Error(w, "bad expire_in", http.StatusBadRequest)
				return
			}
			a.ExpireAt = time.Now().Add(time.Duration(secs) * time.Second)
		}

		r.Body = http.MaxBytesReader(w, r.Body, maxArtifactSize+1<<20)
		mr, err := r.MultipartReader()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		part, err := mr.NextPart()
		for err == nil && part.FormName() != "file" {
			part, err = mr.NextPart()
		}
		if err != nil {
			http.Error(w, "no file part", http.StatusBadRequest)
			return
		}
		a.Filename = filepath.Base(part.FileName())
		if a.Filename == "." || a.Filename == "/" {
			a.Filename = a.Type
		}
		dir := filepath.Join(s.artifactsDir, strconv.FormatInt(j.ID, 10))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			http.Error(w, "storage error", http.StatusInternalServerError)
			return
		}
		tmp, err := os.CreateTemp(dir, ".upload-*")
		if err != nil {
			http.Error(w, "storage error", http.StatusInternalServerError)
			return
		}
		a.Size, err = io.Copy(tmp, io.LimitReader(part, maxArtifactSize+1))
		tmp.Close()
		if err == nil && a.Size > maxArtifactSize {
			err = &http.MaxBytesError{Limit: maxArtifactSize}
		}
		if err == nil {
			err = os.Rename(tmp.Name(), filepath.Join(dir, a.Type)) // one file per type; the name is kept in the record
		}
		if err != nil {
			os.Remove(tmp.Name())
			if errors.As(err, new(*http.MaxBytesError)) {
				http.Error(w, "413 Request Entity Too Large", http.StatusRequestEntityTooLarge)
				return
			}
			slog.Info(fmt.Sprintf("job %d: saving artifact %s: %v", j.ID, a.Type, err))
			http.Error(w, "storage error", http.StatusInternalServerError)
			return
		}

		s.mu.Lock()
		kept := []pipeline.Artifact{a}
		for _, o := range j.Artifacts {
			if o.Type != a.Type {
				kept = append(kept, o)
			}
		}
		j.Artifacts = kept
		jobID := j.ID
		s.save(j)
		s.mu.Unlock()
		slog.Info(fmt.Sprintf("job %d (%s): artifact %s %s, %d bytes", jobID, j.Name, a.Type, a.Filename, a.Size))

		if p := reports.For(a.Type); p != nil {
			func() { // synchronous so the job's finished event never precedes its stored report
				f, err := os.Open(filepath.Join(s.artifactsDir, strconv.FormatInt(jobID, 10), p.Name()))
				if err != nil {
					slog.Info(fmt.Sprintf("job %d: open report %s: %v", jobID, a.Type, err))
					return
				}
				defer f.Close()
				data, err := p.Parse(f)
				if err != nil {
					slog.Info(fmt.Sprintf("job %d: parse report %s: %v", jobID, a.Type, err))
					return
				}
				if err := s.store.InsertReport(jobID, a.Type, data); err != nil {
					slog.Info(fmt.Sprintf("job %d: save report %s: %v", jobID, a.Type, err))
				}
			}()
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, "{}")
	})

	// A running job downloads the archive of a job it depends on: in its pipeline, or a needs:pipeline:job target.
	rt.GET("/jobs/:id/artifacts", func(c *gin.Context) {
		w := c.Writer
		r := c.Request
		id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
		token := r.Header.Get("JOB-TOKEN")
		s.mu.Lock()
		j := s.jobs[id]
		allowed := false
		if j != nil {
			for _, q := range s.pipelines {
				if q != j.Pipeline && !s.sameHierarchy(q, j.Pipeline) {
					continue
				}
				for _, o := range q.Jobs {
					allowed = allowed || (subtle.ConstantTimeCompare([]byte(o.Token), []byte(token)) == 1 && o.State == pipeline.Running && s.mayDownload(o, j))
				}
			}
		}
		s.mu.Unlock()
		if !allowed {
			http.Error(w, "403 Forbidden", http.StatusForbidden)
			return
		}
		s.serveArtifact(w, r, id, "archive")
	})
}

// serveArtifact sends a job's uploaded file of the given type.
func (s *Server) serveArtifact(w http.ResponseWriter, r *http.Request, id int64, typ string) {
	s.mu.Lock()
	var a *pipeline.Artifact
	if j := s.jobs[id]; j != nil {
		for i := range j.Artifacts {
			if j.Artifacts[i].Type == typ {
				c := j.Artifacts[i]
				a = &c
			}
		}
	}
	s.mu.Unlock()
	if a == nil {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(s.artifactsDir, strconv.FormatInt(id, 10), typ))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Disposition", `attachment; filename="`+a.Filename+`"`)
	http.ServeContent(w, r, a.Filename, time.Time{}, f)
}

// ServeArtifact is serveArtifact for the UI, which checks the type itself.
func (s *Server) ServeArtifact(w http.ResponseWriter, r *http.Request, id int64, typ string) {
	if !artifactType.MatchString(typ) {
		http.NotFound(w, r)
		return
	}
	s.serveArtifact(w, r, id, typ)
}

// ExpireArtifacts deletes artifacts past their expire_in.
func (s *Server) ExpireArtifacts(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		var kept []pipeline.Artifact
		for _, a := range j.Artifacts {
			if a.ExpireAt.IsZero() || a.ExpireAt.After(now) {
				kept = append(kept, a)
				continue
			}
			if err := os.Remove(filepath.Join(s.artifactsDir, strconv.FormatInt(j.ID, 10), a.Type)); err != nil && !os.IsNotExist(err) {
				slog.Info(fmt.Sprintf("job %d: deleting artifact %s: %v", j.ID, a.Type, err))
				kept = append(kept, a)
			}
		}
		if len(kept) != len(j.Artifacts) {
			j.Artifacts = kept
			s.save(j)
		}
	}
}
