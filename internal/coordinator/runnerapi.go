package coordinator

import (
	"cmp"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gciwog/internal/pipeline"
	"gciwog/internal/store"
	"github.com/gin-gonic/gin"
)

// The runner side speaks the GitLab job API as implemented by gitlab-runner's
// network/gitlab.go: verify, request a job, append trace, update the job.

var slugChars = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string) string {
	s = strings.Trim(slugChars.ReplaceAllString(strings.ToLower(s), "-"), "-")
	return strings.TrimRight(s[:min(len(s), 63)], "-")
}

// Predefined are GitLab's predefined variables that make sense without GitLab. Rules see them
// while parsing, so the IDs, known only later, are added by payload.
func (s *Server) Predefined(p *pipeline.Pipeline) map[string]string {
	ev := p.Event
	namespace, name, _ := strings.Cut(ev.Repo, "/")
	host := strings.TrimPrefix(strings.TrimPrefix(s.publicURL, "https://"), "http://")
	source, before := p.Source, ev.Before
	if source == "" {
		source = "push"
	}
	if before == "" {
		before = strings.Repeat("0", 40)
	}
	vars := map[string]string{
		"CI": "true", "GITLAB_CI": "true", "CI_SERVER": "yes",
		"CI_SERVER_URL": s.publicURL, "CI_SERVER_HOST": host, "CI_API_V4_URL": s.publicURL + "/api/v4",
		"CI_TEMPLATE_REGISTRY_HOST": "registry.gitlab.com", // where GitLab's templates take their images from
		"CI_PIPELINE_SOURCE":        source,
		"CI_COMMIT_BEFORE_SHA":      before,
		"CI_PROJECT_PATH":           ev.Repo, "CI_PROJECT_PATH_SLUG": slug(ev.Repo),
		"CI_PROJECT_NAME": name, "CI_PROJECT_NAMESPACE": namespace,
		"CI_DEFAULT_BRANCH": ev.DefaultBranch,
		"CI_COMMIT_SHA":     ev.Sha, "CI_COMMIT_SHORT_SHA": ev.Sha[:min(8, len(ev.Sha))],
		"CI_COMMIT_REF_NAME": ev.Ref, "CI_COMMIT_REF_SLUG": slug(ev.Ref), "CI_COMMIT_BRANCH": ev.Ref,
		"CI_COMMIT_TITLE": ev.Title, "CI_COMMIT_AUTHOR": ev.CommitAuthor,
	}
	if len(ev.OpenMergeRequests) > 0 {
		var open []string
		for _, n := range ev.OpenMergeRequests {
			open = append(open, fmt.Sprintf("%s!%d", ev.Repo, n))
		}
		vars["CI_OPEN_MERGE_REQUESTS"] = strings.Join(open, ",")
	}
	if ev.Tag {
		delete(vars, "CI_COMMIT_BRANCH")
		vars["CI_COMMIT_TAG"], vars["CI_COMMIT_TAG_MESSAGE"] = ev.Ref, ev.TagMessage
	}
	if mr := ev.MergeRequest; mr != nil {
		delete(vars, "CI_COMMIT_BRANCH") // GitLab leaves it out of merge request pipelines
		iid := strconv.Itoa(mr.IID)
		for k, v := range map[string]string{
			"IID": iid, "ID": iid, "TITLE": mr.Title, "PROJECT_PATH": ev.Repo, "SOURCE_PROJECT_PATH": cmp.Or(ev.Fork, ev.Repo),
			"SOURCE_BRANCH_NAME": ev.Ref, "SOURCE_BRANCH_SHA": ev.Sha, "SOURCE_BRANCH_PROTECTED": "false",
			"TARGET_BRANCH_NAME": mr.TargetBranch, "TARGET_BRANCH_SHA": mr.TargetSha, "DIFF_BASE_SHA": mr.TargetSha,
			"LABELS": strings.Join(mr.Labels, ","), "EVENT_TYPE": "detached", "DRAFT": strconv.FormatBool(mr.Draft),
			"REF_PATH": "refs/pull/" + iid + "/head",
		} {
			vars["CI_MERGE_REQUEST_"+k] = v
		}
	}
	return vars
}

// dependencies are the jobs whose artifacts j downloads: dependencies:, else its needs, else every earlier stage.
func dependencies(j *pipeline.Job) []*pipeline.Job {
	p := j.Pipeline
	var out []*pipeline.Job
	switch {
	case j.Spec.Dependencies != nil:
		for _, name := range j.Spec.Dependencies {
			if o := p.Job(name); o != nil {
				out = append(out, o)
			}
		}
	case j.Needs != nil:
		for _, n := range j.Needs {
			if o := p.Job(n.Job); o != nil && n.Artifacts && !n.Remote() {
				out = append(out, o)
			}
		}
	default:
		out = upstream(j)
	}
	return out
}

func orEmpty[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}

// payload builds the job definition the runner executes (spec.Job in gitlab-runner). Call it with the lock held.
func (s *Server) payload(j *pipeline.Job, rn *store.Runner, cloneURL string) map[string]any {
	p := j.Pipeline
	vars := []map[string]any{
		{"key": "CI_JOB_TOKEN", "value": j.Token, "public": false, "masked": true},
		{"key": "CI_REPOSITORY_URL", "value": cloneURL, "public": false, "masked": true},
	}
	public := s.Predefined(p)
	for k, v := range map[string]string{
		"CI_JOB_ID": strconv.FormatInt(j.ID, 10), "CI_JOB_NAME": j.Name, "CI_JOB_STAGE": j.Stage, "CI_JOB_URL": s.jobURL(j),
		"CI_JOB_STARTED_AT": j.Started.UTC().Format(time.RFC3339), "CI_JOB_TIMEOUT": strconv.Itoa(j.Spec.Timeout),
		"CI_PIPELINE_ID": strconv.FormatInt(p.ID, 10), "CI_PIPELINE_IID": strconv.FormatInt(p.ID, 10), "CI_PIPELINE_URL": s.pipelineURL(p),
		"CI_RUNNER_ID": strconv.FormatInt(rn.ID, 10), "CI_RUNNER_DESCRIPTION": rn.Name, "CI_RUNNER_TAGS": strings.Join(rn.Tags, ", "),
	} {
		public[k] = v
	}
	for k, v := range j.Variables {
		public[k] = v
	}
	// Admin-defined scope vars and secrets override YAML variables, and pipeline variables
	// (a manual run's or a trigger's) override both, as in GitLab.
	masked := s.scopeVariables(p, j, public)
	for k, v := range p.Variables {
		public[k] = v
		masked = slices.DeleteFunc(masked, func(m map[string]any) bool { return m["key"] == k })
	}
	keys := make([]string, 0, len(public))
	for k := range public {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		v := map[string]any{"key": k, "value": public[k], "public": true}
		if slices.Contains(j.Spec.Raw, k) && j.Variables[k] == public[k] {
			v["raw"] = true // expand: false; dropped when an admin or pipeline value replaced it
		}
		vars = append(vars, v)
	}
	vars = append(vars, masked...)

	timeout := j.Spec.Timeout
	if timeout == 0 {
		timeout = 3600
	}
	steps := []map[string]any{
		{"name": "script", "script": j.Script, "timeout": timeout, "when": "on_success"},
	}
	if len(j.After) > 0 {
		steps = append(steps, map[string]any{"name": "after_script", "script": j.After, "timeout": 300, "when": "always"})
	}
	image := j.Spec.Image
	if image == nil {
		image = map[string]any{"name": j.Image} // saved before Spec existed
	}
	deps := []map[string]any{}
	for _, d := range append(dependencies(j), j.Fetch...) { // Fetch was set when the job started
		if a := d.Archive(); a != nil {
			// The runner downloads with this token; it is the current job's, as in GitLab.
			deps = append(deps, map[string]any{"id": d.ID, "name": d.Name, "token": j.Token,
				"artifacts_file": map[string]any{"filename": a.Filename, "size": a.Size}})
		}
	}
	// Without it the runner creates a SHA-1 repository and cannot fetch from a SHA-256 one.
	objectFormat := "sha1"
	if len(p.Event.Sha) == 64 {
		objectFormat = "sha256"
	}
	refType, refspec := "branch", "+refs/heads/"+p.Event.Ref+":refs/remotes/origin/"+p.Event.Ref
	switch {
	case p.Event.Tag:
		refType, refspec = "tag", "+refs/tags/"+p.Event.Ref+":refs/tags/"+p.Event.Ref
	case p.Event.Fork != "" && p.Event.MergeRequest != nil:
		// The fork's branch is not in this repository; its commits are, under the pull request's ref.
		refspec = fmt.Sprintf("+refs/pull/%d/head:refs/remotes/origin/%s", p.Event.MergeRequest.IID, p.Event.Ref)
	}
	return map[string]any{
		"id":              j.ID,
		"token":           j.Token,
		"allow_git_fetch": true,
		"job_info":        map[string]any{"name": j.Name, "stage": j.Stage, "project_id": 1, "project_name": p.Event.Repo, "pipeline_id": p.ID},
		"git_info": map[string]any{
			"repo_url": cloneURL, "ref": p.Event.Ref, "sha": p.Event.Sha, "before_sha": p.Event.Sha,
			"ref_type": refType, "depth": 20, "refspecs": []string{refspec}, "repo_object_format": objectFormat,
		},
		"runner_info":  map[string]any{"timeout": timeout},
		"variables":    vars,
		"steps":        steps,
		"image":        image,
		"services":     orEmpty(j.Spec.Services),
		"artifacts":    orEmpty(j.Spec.Artifacts),
		"cache":        orEmpty(j.Spec.Cache),
		"credentials":  []any{},
		"dependencies": deps,
		"features":     map[string]any{"trace_sections": true},
	}
}

func (s *Server) jobByToken(c *gin.Context) *pipeline.Job {
	w, r := c.Writer, c.Request
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	j := s.jobs[id]
	if j == nil {
		http.NotFound(w, r)
		return nil
	}
	// A token works only while its job runs, as on GitLab: a finished job's token is no use if it leaks.
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("JOB-TOKEN")), []byte(j.Token)) != 1 || !pipeline.Active(j.State) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return nil
	}
	s.jobContact(j.RunnerID)
	return j
}

// jobContact records a contact from the runner of a job sending its log or state: a runner with
// all its slots busy stops polling for jobs, and must not show as offline while it works.
func (s *Server) jobContact(runnerID int64) {
	s.runnersMu.Lock()
	defer s.runnersMu.Unlock()
	now := time.Now()
	if runnerID == 0 || now.Sub(s.contactSaved[runnerID]) <= contactEvery {
		return
	}
	s.contactSaved[runnerID] = now
	if err := s.store.TouchRunner(runnerID, now); err != nil {
		slog.Info(fmt.Sprintf("runner %d: saving contact: %v", runnerID, err))
		return
	}
	s.bus.publish("runner", runnerEvent{ID: runnerID, LastContact: now.UTC().Format(time.RFC3339)})
}

const (
	maxTracePatch = 8 << 20   // One log upload; gitlab-runner's default output_limit caps a whole log at 4 MiB
	maxTrace      = 128 << 20 // A job's whole log
)

// runnerRequest is the body gitlab-runner sends to the runner endpoints (common.JobRequest and friends).
type runnerRequest struct {
	Token string `json:"token"`
	Info  struct {
		Version, Platform, Architecture, Executor string
	} `json:"info"`
}

// contactEvery is how often a polling runner's contact is saved to the store.
const contactEvery = 30 * time.Second

// runner authenticates a runner request and records the contact. Call it without the lock: it may
// read the store, and requests with made-up tokens must not hold up the coordinator.
func (s *Server) runner(w http.ResponseWriter, r *http.Request) (*store.Runner, *runnerRequest) {
	var req runnerRequest
	json.NewDecoder(r.Body).Decode(&req)
	if req.Token == "" {
		http.Error(w, "403 Forbidden", http.StatusForbidden)
		return nil, nil
	}
	// Read on every request, an indexed lookup, so a runner deleted by another process (gciwog
	// runner delete) is refused at once. Memory only keeps when its contact was last saved.
	rn, err := s.store.RunnerByToken(req.Token)
	if err != nil {
		slog.Error(fmt.Sprintf("looking up a runner: %v", err))
		http.Error(w, "storage error", http.StatusInternalServerError)
		return nil, nil
	}
	s.runnersMu.Lock()
	defer s.runnersMu.Unlock()
	if rn == nil { // unknown, or deleted
		http.Error(w, "403 Forbidden", http.StatusForbidden)
		return nil, nil
	}
	saved := s.contactSaved[rn.ID] // zero after a restart, so the first contact is saved
	// Save at most every 30 seconds: runners poll every few seconds, and the runners page reads
	// the store and shows a runner online for a minute after its last contact.
	persist := time.Since(saved) > contactEvery || rn.Version != req.Info.Version
	rn.Contacted = time.Now()
	if req.Info.Version != "" {
		rn.Version, rn.Executor = req.Info.Version, req.Info.Executor
		rn.Platform = req.Info.Platform + "/" + req.Info.Architecture
	}
	rn.IP = clientIP(r)
	if persist {
		s.contactSaved[rn.ID] = rn.Contacted
		if err := s.store.UpdateRunnerContact(rn); err != nil {
			slog.Info(fmt.Sprintf("runner %d: saving contact: %v", rn.ID, err))
		}
		s.bus.publish("runner", runnerEvent{ID: rn.ID, Name: rn.Name, LastContact: rn.Contacted.UTC().Format(time.RFC3339)})
	}
	return rn, &req
}

// clientIP is for display only: behind a proxy the address comes from its headers.
func clientIP(r *http.Request) string {
	if ip := r.Header.Get("Cf-Connecting-Ip"); ip != "" {
		return ip
	}
	if ip, _, ok := strings.Cut(r.Header.Get("X-Forwarded-For"), ","); ok || ip != "" {
		return strings.TrimSpace(ip)
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

// runnerAPI serves the subset of the GitLab job API that gitlab-runner needs.
func (s *Server) runnerAPI(rt gin.IRouter) {
	rt.POST("/runners/verify", func(c *gin.Context) {
		w := c.Writer
		rn, _ := s.runner(w, c.Request)
		if rn == nil {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"id": rn.ID})
	})

	// gitlab-runner unregister: the runner removes itself. One an admin already deleted gets 204
	// too, so that gitlab-runner drops it from its config.
	rt.DELETE("/runners", func(c *gin.Context) {
		var req runnerRequest
		json.NewDecoder(c.Request.Body).Decode(&req)
		w := c.Writer
		rn, err := s.store.RunnerByToken(req.Token)
		switch {
		case err != nil:
			http.Error(w, "storage error", http.StatusInternalServerError)
			return
		case rn == nil:
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if err := s.DeleteRunner(rn.ID); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	// Runner managers (one per machine sharing a token) are not tracked, so there is nothing to remove.
	rt.DELETE("/runners/managers", func(c *gin.Context) {
		w := c.Writer
		rn, _ := s.runner(w, c.Request)
		if rn != nil {
			w.WriteHeader(http.StatusNoContent)
		}
	})

	rt.POST("/jobs/request", func(c *gin.Context) {
		w := c.Writer
		r := c.Request
		rn, _ := s.runner(w, r)
		if rn == nil {
			return
		}
		s.mu.Lock()
		j := s.next(rn)
		if j != nil {
			j.State, j.Started, j.Seen, j.RunnerID = pipeline.Running, time.Now(), time.Now(), rn.ID
			s.save(j)
		}
		s.mu.Unlock()
		if j == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		// Forge clone URLs carry short-lived tokens, so they are made when the job starts.
		p := j.Pipeline
		cloneURL := p.CloneURL
		if p.Forge != nil {
			var err error
			if cloneURL, err = p.Forge.CloneURL(p.Event); err != nil {
				slog.Info(fmt.Sprintf("job %d: clone URL: %v; back to pending", j.ID, err))
				s.mu.Lock()
				j.State, j.Started, j.RunnerID = pipeline.Pending, time.Time{}, 0
				s.save(j)
				s.mu.Unlock()
				http.Error(w, "forge unavailable", http.StatusServiceUnavailable)
				return
			}
		}
		denied := s.projectAccess(j)
		s.mu.Lock()
		fetch, err := s.crossDeps(j, denied)
		j.Fetch = fetch
		reason := "missing_dependency_failure"
		var body map[string]any
		var tokens []map[string]any
		if err == nil {
			reason = "api_failure"
			body = s.payload(j, rn, cloneURL)
			tokens, err = s.idTokens(j, rn, body["variables"].([]map[string]any))
		}
		if err != nil {
			msg := []byte("ERROR: " + err.Error() + "\n")
			if s.store.AppendTrace(j.ID, len(j.Trace), msg) == nil {
				j.Trace = append(j.Trace, msg...)
			}
			var changed []change
			switch j.State {
			case pipeline.Running:
				changed = s.finish(j, pipeline.Failed, reason, 0)
			case pipeline.Canceling: // canceled while the clone URL was being made
				changed = s.finish(j, pipeline.Canceled, "", 0)
			}
			s.mu.Unlock()
			s.reportAll(changed)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		s.mu.Unlock()
		body["variables"] = append(body["variables"].([]map[string]any), tokens...)
		slog.Info(fmt.Sprintf("job %d (%s) -> runner %d (%s)", j.ID, j.Name, rn.ID, rn.Name))
		s.report(j, pipeline.Running)
		s.bus.publish("job", jobEvent{ID: j.ID, PipelineID: j.Pipeline.ID, Name: j.Name, Status: pipeline.Running})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(body)
	})

	rt.PATCH("/jobs/:id/trace", func(c *gin.Context) {
		w := c.Writer
		r := c.Request
		// Read before taking the lock, so a slow upload does not stall every other request.
		buf, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxTracePatch))
		if err != nil {
			http.Error(w, "log upload too large", http.StatusRequestEntityTooLarge)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		j := s.jobByToken(c)
		if j == nil {
			return
		}
		j.Seen = time.Now()
		var start, end int
		if _, err := fmt.Sscanf(r.Header.Get("Content-Range"), "%d-%d", &start, &end); err != nil {
			http.Error(w, "bad Content-Range", http.StatusBadRequest)
			return
		}
		w.Header().Set("Job-Status", j.State) // "canceling" asks the runner to stop, running after_script first
		if start != len(j.Trace) {
			w.Header().Set("Range", fmt.Sprintf("0-%d", len(j.Trace)))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		if len(j.Trace)+len(buf) > maxTrace {
			http.Error(w, "job log too large", http.StatusRequestEntityTooLarge)
			return
		}
		if err := s.store.AppendTrace(j.ID, start, buf); err != nil {
			slog.Info(fmt.Sprintf("job %d: saving log: %v", j.ID, err))
			http.Error(w, "storage error", http.StatusInternalServerError)
			return
		}
		j.Trace = append(j.Trace, buf...)
		s.bcast.notify(j.ID)
		w.Header().Set("Range", fmt.Sprintf("0-%d", len(j.Trace)))
		w.WriteHeader(http.StatusAccepted)
	})

	rt.PUT("/jobs/:id", func(c *gin.Context) {
		w := c.Writer
		r := c.Request
		var req struct {
			State         string `json:"state"`
			FailureReason string `json:"failure_reason"`
			ExitCode      int    `json:"exit_code"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		j := s.jobByToken(c)
		if j == nil {
			s.mu.Unlock()
			return
		}
		j.Seen = time.Now()
		final := req.State == pipeline.Success || req.State == pipeline.Failed || req.State == pipeline.Canceled
		finished := final && (j.State == pipeline.Running || j.State == pipeline.Canceling)
		// A release is created after the script passed, like GitLab's release step; the job finishes then.
		releasing := finished && j.State == pipeline.Running && req.State == pipeline.Success && j.Spec.Release != nil
		var changed []change
		switch {
		case releasing:
		case finished && j.State == pipeline.Canceling:
			changed = s.finish(j, pipeline.Canceled, "", req.ExitCode)
		case finished:
			changed = s.finish(j, req.State, req.FailureReason, req.ExitCode)
		}
		w.Header().Set("Job-Status", j.State)
		s.mu.Unlock()
		w.WriteHeader(http.StatusOK)

		if releasing {
			go s.release(j, req.ExitCode)
			return
		}
		if !finished {
			return
		}
		slog.Info(fmt.Sprintf("job %d (%s) finished: %s %s (exit %d)", j.ID, j.Name, j.State, j.FailureReason, req.ExitCode))
		s.reportAll(changed)
	})

	s.artifactsAPI(rt)
}

// scopeVariables merges the job's scope vars and secrets into public by specificity
// (forge < org < repo, all-env < env-specific). A key whose winning row is a secret
// leaves public and is returned as a masked variable instead.
func (s *Server) scopeVariables(p *pipeline.Pipeline, j *pipeline.Job, public map[string]string) []map[string]any {
	if p.ForgeName == "" || !p.Trusted() {
		return nil // a fork's code that nobody approved gets no admin values
	}
	org, repo, _ := strings.Cut(p.Event.Repo, "/")
	env := j.Spec.Environment
	type row struct {
		rank       int
		key, value string
		secret     bool
	}
	rank := func(org, repo, env string) int {
		r := 0
		if repo != "" {
			r = 4
		} else if org != "" {
			r = 2
		}
		if env != "" {
			r++
		}
		return r
	}
	var rows []row
	vars, err := s.store.ScopeVars(p.ForgeName, org, repo, env)
	if err != nil {
		slog.Error(fmt.Sprintf("job %d: loading scope variables: %v", j.ID, err))
	}
	for _, v := range vars {
		rows = append(rows, row{rank(v.Org, v.Repo, v.Env), v.Key, v.Value, false})
	}
	secrets, err := s.store.ScopeSecrets(p.ForgeName, org, repo, env)
	if err != nil {
		slog.Error(fmt.Sprintf("job %d: loading scope secrets: %v", j.ID, err))
	}
	for _, v := range secrets {
		rows = append(rows, row{rank(v.Org, v.Repo, v.Env), v.Key, v.Value, true})
	}
	slices.SortStableFunc(rows, func(a, b row) int { return a.rank - b.rank })
	secret := map[string]string{}
	for _, r := range rows {
		if r.secret {
			secret[r.key] = r.value
			delete(public, r.key)
		} else {
			public[r.key] = r.value
			delete(secret, r.key)
		}
	}
	keys := slices.Sorted(maps.Keys(secret))
	out := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		// Raw: a secret is taken literally, so a $ in a password is not read as a variable.
		out = append(out, map[string]any{"key": k, "value": secret[k], "public": false, "raw": true, "masked": true})
	}
	return out
}
