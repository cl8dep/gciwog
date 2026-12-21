package coordinator

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"gciwog/internal/artifacts"
	"gciwog/internal/coordinator/reports"
	"gciwog/internal/pipeline"
	"github.com/gin-gonic/gin"
)

const defaultExpiry = 30 * 24 * time.Hour // GitLab's default expire_in

var maxArtifactSize int64 = 100 << 20 // GitLab's default limit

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
		if !artifacts.TypePattern.MatchString(a.Type) {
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
		unlock := s.lockJobArtifacts(j.ID)
		// The reader fails past the limit, which aborts the write and keeps any earlier object of this type.
		a.Size, err = s.artifacts.Put(r.Context(), j.ID, a.Type, &limitedReader{r: part, left: maxArtifactSize}) // one object per type; the name is kept in the record
		if err != nil {
			unlock()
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
		unlock()
		slog.Info(fmt.Sprintf("job %d (%s): artifact %s %s, %d bytes", jobID, j.Name, a.Type, a.Filename, a.Size))

		if p := reports.For(a.Type); p != nil {
			func() { // synchronous so the job's finished event never precedes its stored report
				f, _, err := s.artifacts.Open(r.Context(), jobID, a.Type)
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

	// A running job downloads the archive of a job it depends on: in its pipeline, a needs:pipeline:job target or a needs:project one.
	rt.GET("/jobs/:id/artifacts", func(c *gin.Context) {
		w := c.Writer
		r := c.Request
		id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
		token := r.Header.Get("JOB-TOKEN")
		s.mu.Lock()
		j := s.jobs[id]
		allowed := false
		if j != nil {
			if o := s.tokens[token]; o != nil && token != "" {
				allowed = o.State == pipeline.Running && s.mayDownload(o, j)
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
	f, size, err := s.artifacts.Open(r.Context(), id, typ)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Disposition", `attachment; filename="`+a.Filename+`"`)
	if rs, ok := f.(io.ReadSeeker); ok {
		http.ServeContent(w, r, a.Filename, time.Time{}, rs)
		return
	}
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	io.Copy(w, f)
}

// ServeArtifact is serveArtifact for the UI, which checks the type itself.
func (s *Server) ServeArtifact(w http.ResponseWriter, r *http.Request, id int64, typ string) {
	if !artifacts.TypePattern.MatchString(typ) {
		http.NotFound(w, r)
		return
	}
	s.serveArtifact(w, r, id, typ)
}

// limitedReader fails with a MaxBytesError once more than left bytes are read.
type limitedReader struct {
	r    io.Reader
	left int64
}

func (l *limitedReader) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	if l.left -= int64(n); l.left < 0 {
		return n, &http.MaxBytesError{Limit: maxArtifactSize}
	}
	return n, err
}

// ExpireArtifacts deletes artifacts past their expire_in. Store calls run without the main lock, as they may be remote.
func (s *Server) ExpireArtifacts(now time.Time) {
	type ref struct {
		job *pipeline.Job
		a   pipeline.Artifact
	}
	var due []ref
	s.mu.Lock()
	for _, j := range s.jobs {
		for _, a := range j.Artifacts {
			if !a.ExpireAt.IsZero() && !a.ExpireAt.After(now) {
				due = append(due, ref{j, a})
			}
		}
	}
	s.mu.Unlock()
	for _, d := range due {
		unlock := s.lockJobArtifacts(d.job.ID)
		// A re-upload since the scan replaced the record: leave it and its object alone.
		s.mu.Lock()
		current := slices.ContainsFunc(d.job.Artifacts, func(a pipeline.Artifact) bool { return a == d.a })
		s.mu.Unlock()
		if current {
			if err := s.artifacts.Delete(d.job.ID, d.a.Type); err != nil {
				slog.Info(fmt.Sprintf("job %d: deleting artifact %s: %v", d.job.ID, d.a.Type, err))
			} else {
				s.mu.Lock()
				d.job.Artifacts = slices.DeleteFunc(d.job.Artifacts, func(a pipeline.Artifact) bool { return a == d.a })
				s.save(d.job)
				s.mu.Unlock()
			}
		}
		unlock()
	}
}

// lockJobArtifacts serializes the object writes and deletes of one job, so expiry never removes a fresh upload.
// ponytail: locks are never freed; one mutex per job that ever stored artifacts.
func (s *Server) lockJobArtifacts(id int64) (unlock func()) {
	m, _ := s.jobLocks.LoadOrStore(id, &sync.Mutex{})
	m.(*sync.Mutex).Lock()
	return m.(*sync.Mutex).Unlock
}
