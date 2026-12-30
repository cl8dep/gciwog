package coordinator

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
)

// ErrBadRun is a manual run that cannot start because of what was asked: an unknown repo or
// ref, a variable outside its options, or workflow:rules that leave nothing to run.
var ErrBadRun = errors.New("cannot run the pipeline")

// manual resolves ref of a registered repo into the web pipeline a manual run starts.
func (s *Server) manual(forgeName, repo, ref string, tag bool, source string) (*pipeline.Pipeline, forge.Forge, error) {
	f := s.forges[forgeName]
	if f == nil {
		return nil, nil, fmt.Errorf("%w: unknown forge %s", ErrBadRun, forgeName)
	}
	org, name, _ := strings.Cut(repo, "/")
	r, err := s.store.GetRepo(forgeName, org, name)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %s is not registered; push to it once first", ErrBadRun, repo)
	}
	ev, err := f.Resolve(forge.Event{Repo: repo, Ref: ref, Scope: r.Scope})
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %s %q: %v", ErrBadRun, repo, ref, err)
	}
	ev.Tag = tag
	return &pipeline.Pipeline{ForgeName: forgeName, Forge: f, Event: ev, Created: time.Now(), Source: source}, f, nil
}

// ReadFile reads a file of a pipeline's repository at its commit.
func (s *Server) ReadFile(forgeName string, ev forge.Event, path string) ([]byte, error) {
	f := s.forges[forgeName]
	if f == nil {
		return nil, fmt.Errorf("unknown forge %s", forgeName)
	}
	return f.ReadFile(ev, path)
}

// RunForm returns the variables the run pipeline form prefills for ref of repo.
func (s *Server) RunForm(forgeName, repo, ref string, tag bool) ([]pipeline.FormVar, error) {
	p, f, err := s.manual(forgeName, repo, ref, tag, "web")
	if err != nil {
		return nil, err
	}
	data, err := f.ReadFile(p.Event, ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrBadRun, ConfigPath, err)
	}
	vs, err := pipeline.FormVariables(data, s.parseContext(p, f))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadRun, err)
	}
	return vs, nil
}

// RunPipeline starts a pipeline for ref of repo with CI_PIPELINE_SOURCE=web. Its variables
// override the file's and the admin-defined ones.
func (s *Server) RunPipeline(forgeName, repo, ref string, tag bool, vars map[string]string, author *forge.Author) (int64, error) {
	return s.run("web", forgeName, repo, ref, tag, vars, author)
}

// Trigger starts a pipeline like RunPipeline, with CI_PIPELINE_SOURCE=trigger, for a trigger token. Its author is
// named after the token and has no login, so needs:project from it is denied when sign in is configured.
func (s *Server) Trigger(forgeName, repo, ref string, tag bool, vars map[string]string, token string) (int64, error) {
	name := "trigger"
	if token != "" {
		name += ": " + token
	}
	return s.run("trigger", forgeName, repo, ref, tag, vars, &forge.Author{Name: name})
}

func (s *Server) run(source, forgeName, repo, ref string, tag bool, vars map[string]string, author *forge.Author) (int64, error) {
	p, f, err := s.manual(forgeName, repo, ref, tag, source)
	if err != nil {
		return 0, err
	}
	p.Event.Author, p.Variables = author, vars
	if !tag {
		open, err := f.OpenMergeRequests(p.Event)
		if err != nil {
			slog.Info(fmt.Sprintf("%s@%s: open merge requests: %v", repo, p.Event.Ref, err))
		}
		p.Event.OpenMergeRequests = open
	}
	data, err := f.ReadFile(p.Event, ConfigPath)
	if err != nil {
		return 0, fmt.Errorf("%w: %s: %v", ErrBadRun, ConfigPath, err)
	}
	ctx := s.parseContext(p, f)
	form, err := pipeline.FormVariables(data, ctx)
	if err == nil {
		for _, v := range form {
			if x, ok := vars[v.Key]; ok && v.Options != nil && !slices.Contains(v.Options, x) {
				return 0, fmt.Errorf("%w: %s must be one of %s", ErrBadRun, v.Key, strings.Join(v.Options, ", "))
			}
		}
	}
	cfg, err := pipeline.ParseConfig(data, ctx)
	switch {
	case errors.Is(err, pipeline.ErrFiltered):
		return 0, fmt.Errorf("%w: %v", ErrBadRun, err)
	case err != nil:
		p.Error = err.Error() // like a push, a broken file still makes a failed pipeline to look at
	default:
		p.Apply(cfg)
	}
	if err := s.launch(p); err != nil {
		return 0, err
	}
	return p.ID, nil
}
