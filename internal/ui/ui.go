// Package ui serves a server-rendered web UI with pipelines, jobs, steps and logs.
// Its layout follows GitLab's CI pages so GitLab users feel at home.
package ui

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"gciwog/internal/auth"
	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
	"gciwog/internal/store"
	"github.com/go-chi/chi/v5"
)

// Source gives read access to pipelines and jobs while holding their lock.
type Source interface {
	Read(fn func(pipelines []*pipeline.Pipeline, jobs map[int64]*pipeline.Job))
	ReadRunners(fn func([]*store.Runner))
	CreateRunner(name string, tags []string, runUntagged bool) (token string, err error)
	DeleteRunner(id int64) error
	PublicURL() string
	Play(id int64) error
	Retry(id int64) error
	Cancel(id int64) error
	CancelPipeline(id int64) error
	ServeArtifact(w http.ResponseWriter, r *http.Request, id int64, typ string)
}

//go:embed templates/*.html static
var files embed.FS

var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"short":  short,
	"ago":    ago,
	"clock":  clock,
	"human":  human,
	"label":  label,
	"gi":     gi,
	"ci":     ciIcon,
	"jstate": jobState,
	"active": pipeline.Active,
	"expires": func(t time.Time) string {
		if t.IsZero() {
			return "These artifacts never expire."
		}
		return "These artifacts expire " + strings.TrimSuffix(ago(time.Now().Add(time.Since(t))), " ago") + " from now."
	},
	"logo":     func() template.HTML { return productLogo },
	"hms":      hms,
	"long":     long,
	"ansi":     ansiHTML,
	"initials": initials,
	"words":    func(s string) string { return strings.ReplaceAll(s, "_", " ") },
	"jobTook":  jobTook,
	"pipeTook": pipeTook,
	"title": func(p *pipeline.Pipeline) string {
		if p.Name != "" {
			return p.Name
		}
		if p.Event.Title != "" {
			return p.Event.Title
		}
		return "Commit " + short(p.Event.Sha)
	},
	"link": func(href, text string, active bool, count int) link { return link{href, text, active, count} },
	"navItem": func(href, text, icon string, active bool) map[string]any {
		return map[string]any{"Href": href, "Text": text, "Icon": icon, "Active": active}
	},
	"side": func(title, value string) map[string]string { return map[string]string{"Title": title, "Value": value} },
	"avatar": func(name string, size int) map[string]any {
		return map[string]any{"Name": name, "Size": size, "Bg": len(name)%7 + 1}
	},
	"finished": func(p *pipeline.Pipeline) string {
		if _, end := p.Span(); !end.IsZero() && !pipeline.Active(p.Status()) {
			return ago(end)
		}
		return ""
	},
	"online": func(r *store.Runner) bool { return time.Since(r.Contacted) < time.Minute },
	"queued": func(j *pipeline.Job) time.Duration {
		if j.Started.IsZero() {
			return time.Since(j.Pipeline.Created)
		}
		return j.Started.Sub(j.Pipeline.Created)
	},
}).ParseFS(files, "templates/*.html"))

// link is a nav item, tab or breadcrumb. Count < 0 hides the counter badge.
type link struct {
	Href, Text string
	Active     bool
	Count      int
}

// Routes registers the UI pages. Active pages poll for updates from the browser.
func Routes(rt chi.Router, src Source, a *auth.Auth) {
	static, _ := fs.Sub(files, "static")
	rt.Get("/static/*", http.StripPrefix("/static/", http.FileServerFS(static)).ServeHTTP)
	a.Routes(rt)
	rt.Get("/login", func(w http.ResponseWriter, r *http.Request) {
		if !a.Enabled() {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		page(w, r, "login", map[string]any{"Title": "Sign in", "Next": r.URL.Query().Get("next")})
	})
	rt.Group(func(rt chi.Router) {
		rt.Use(a.Require)
		pageRoutes(rt, src)
		jobActions(rt, src)
		pipelineActions(rt, src)
		rt.Group(func(rt chi.Router) {
			rt.Use(adminOnly)
			adminRoutes(rt, src)
		})
	})
}

func pageRoutes(rt chi.Router, src Source) {
	rt.Get("/", func(w http.ResponseWriter, r *http.Request) {
		u := auth.From(r)
		render(w, r, src, "pipelines", func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) (map[string]any, bool) {
			var list []*pipeline.Pipeline
			for _, p := range slices.Backward(ps) {
				if u.Can(p.Event.Repo, forge.Read) {
					list = append(list, p)
				}
			}
			active := slices.ContainsFunc(list, func(p *pipeline.Pipeline) bool { return pipeline.Active(p.Status()) })
			return map[string]any{"Nav": "pipelines", "Title": "Pipelines", "Crumbs": []link{{Href: "/", Text: "Pipelines"}}, "Pipelines": list, "Active": active}, true
		})
	})

	rt.Get("/jobs", func(w http.ResponseWriter, r *http.Request) {
		u := auth.From(r)
		render(w, r, src, "jobs", func(_ []*pipeline.Pipeline, jobs map[int64]*pipeline.Job) (map[string]any, bool) {
			list := make([]*pipeline.Job, 0, len(jobs))
			for _, j := range jobs {
				if u.Can(j.Pipeline.Event.Repo, forge.Read) {
					list = append(list, j)
				}
			}
			slices.SortFunc(list, func(a, b *pipeline.Job) int { return int(b.ID - a.ID) })
			active := slices.ContainsFunc(list, func(j *pipeline.Job) bool { return pipeline.Active(j.State) })
			return map[string]any{"Nav": "jobs", "Title": "Jobs", "Crumbs": []link{{Href: "/jobs", Text: "Jobs"}}, "Jobs": list, "Active": active}, true
		})
	})

	rt.Get("/pipelines/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.Atoi(r.PathValue("id"))
		tab := r.URL.Query().Get("tab")
		u := auth.From(r)
		render(w, r, src, "pipeline", func(ps []*pipeline.Pipeline, jobs map[int64]*pipeline.Job) (map[string]any, bool) {
			if id < 1 || id > len(ps) || !u.Can(ps[id-1].Event.Repo, forge.Read) {
				return nil, false
			}
			p := ps[id-1]
			crumbs := []link{{Href: "/", Text: "Pipelines"}, {Href: r.URL.Path, Text: "#" + strconv.FormatInt(p.ID, 10)}}
			title := fmt.Sprintf("Pipeline #%d", p.ID)
			return map[string]any{"Nav": "pipelines", "Title": title, "Crumbs": crumbs, "P": p, "Tab": tab, "Active": pipeline.Active(p.Status()),
				"Upstream": upstream(p, jobs), "Downstream": downstream(ps), "CanWrite": u.Can(p.Event.Repo, forge.Write)}, true
		})
	})

	rt.Get("/jobs/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		u := auth.From(r)
		runners := map[int64]string{} // read before render: both take the server lock
		src.ReadRunners(func(rs []*store.Runner) {
			for _, rn := range rs {
				runners[rn.ID] = rn.Name
			}
		})
		render(w, r, src, "job", func(ps []*pipeline.Pipeline, jobs map[int64]*pipeline.Job) (map[string]any, bool) {
			j := jobs[id]
			if j == nil || !u.Can(j.Pipeline.Event.Repo, forge.Read) {
				return nil, false
			}
			var stage pipeline.Stage
			for _, s := range j.Pipeline.Stages() {
				if s.Name == j.Stage {
					stage = s
				}
			}
			crumbs := []link{{Href: "/jobs", Text: "Jobs"}, {Href: r.URL.Path, Text: "#" + strconv.FormatInt(j.ID, 10)}}
			title := fmt.Sprintf("%s (#%d)", j.Name, j.ID)
			return map[string]any{"Nav": "jobs", "Title": title, "Crumbs": crumbs, "J": j, "Runner": runners[j.RunnerID], "Stage": stage, "Steps": parseSteps(j.Trace), "Active": pipeline.Active(j.State),
				"Downstream": downstream(ps)[j.ID], "Latest": j.Pipeline.Job(j.Name), "CanWrite": u.Can(j.Pipeline.Event.Repo, forge.Write)}, true
		})
	})

	rt.Get("/jobs/{id}/artifacts/{type}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if !allowed(w, r, src, id, forge.Read) {
			return
		}
		src.ServeArtifact(w, r, id, r.PathValue("type"))
	})
}

// allowed tells whether the user has need on job id's repository, and answers the request when not.
// A job they cannot see is not found, so its existence does not leak.
func allowed(w http.ResponseWriter, r *http.Request, src Source, id int64, need forge.Access) bool {
	u := auth.From(r)
	read, ok := false, false
	src.Read(func(_ []*pipeline.Pipeline, jobs map[int64]*pipeline.Job) {
		if j := jobs[id]; j != nil {
			read, ok = u.Can(j.Pipeline.Event.Repo, forge.Read), u.Can(j.Pipeline.Event.Repo, need)
		}
	})
	switch {
	case !read:
		http.Error(w, "not found", http.StatusNotFound)
	case !ok:
		http.Error(w, "you need write access to the repository", http.StatusForbidden)
	}
	return ok
}

// jobActions change a job's state, which needs write access to its repository.
func jobActions(rt chi.Router, src Source) {
	for action, do := range map[string]func(int64) error{"play": src.Play, "retry": src.Retry, "cancel": src.Cancel} {
		rt.Post("/jobs/{id}/"+action, func(w http.ResponseWriter, r *http.Request) {
			id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
			if !allowed(w, r, src, id, forge.Write) {
				return
			}
			if err := do(id); err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("/jobs/%d", id), http.StatusSeeOther)
		})
	}
}

func pipelineActions(rt chi.Router, src Source) {
	rt.Post("/pipelines/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		u := auth.From(r)
		read, write := false, false
		src.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) {
			if id >= 1 && int(id) <= len(ps) {
				repo := ps[id-1].Event.Repo
				read, write = u.Can(repo, forge.Read), u.Can(repo, forge.Write)
			}
		})
		switch {
		case !read:
			http.Error(w, "not found", http.StatusNotFound)
			return
		case !write:
			http.Error(w, "you need write access to the repository", http.StatusForbidden)
			return
		}
		if err := src.CancelPipeline(id); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("/pipelines/%d", id), http.StatusSeeOther)
	})
}

func adminOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !auth.From(r).Admin {
			http.Error(w, "only admins manage runners", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// adminRoutes manage runners. Runner tokens give access to jobs and their clone credentials.
func adminRoutes(rt chi.Router, src Source) {
	rt.Get("/admin/runners", func(w http.ResponseWriter, r *http.Request) {
		var runners []store.Runner
		src.ReadRunners(func(rs []*store.Runner) {
			for _, rn := range rs {
				runners = append(runners, *rn)
			}
		})
		page(w, r, "runners", map[string]any{"Nav": "runners", "Title": "Runners", "Crumbs": []link{{Href: "/admin/runners", Text: "Runners"}}, "Runners": runners})
	})

	newCrumbs := []link{{Href: "/admin/runners", Text: "Runners"}, {Href: "/admin/runners/new", Text: "New"}}
	rt.Get("/admin/runners/new", func(w http.ResponseWriter, r *http.Request) {
		page(w, r, "newrunner", map[string]any{"Nav": "runners", "Title": "New runner", "Crumbs": newCrumbs})
	})

	rt.Post("/admin/runners", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimSpace(r.FormValue("name"))
		var tags []string
		for _, t := range strings.Split(r.FormValue("tags"), ",") {
			if t = strings.TrimSpace(t); t != "" && !slices.Contains(tags, t) {
				tags = append(tags, t)
			}
		}
		untagged := r.FormValue("run_untagged") != ""
		fail := func(msg string) {
			w.WriteHeader(http.StatusBadRequest)
			page(w, r, "newrunner", map[string]any{"Nav": "runners", "Title": "New runner", "Crumbs": newCrumbs, "Error": msg})
		}
		switch {
		case name == "":
			fail("A runner needs a name.")
			return
		case len(tags) == 0 && !untagged:
			fail("A runner without tags must run untagged jobs, or it never gets a job.")
			return
		}
		token, err := src.CreateRunner(name, tags, untagged)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store") // the page holds the token
		page(w, r, "registerrunner", map[string]any{"Nav": "runners", "Title": "Register runner", "Crumbs": newCrumbs,
			"Name": name, "Token": token, "URL": src.PublicURL()})
	})

	rt.Post("/admin/runners/{id}/delete", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err := src.DeleteRunner(id); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, "/admin/runners", http.StatusSeeOther)
	})
}

func page(w http.ResponseWriter, r *http.Request, name string, data map[string]any) {
	data["User"] = auth.From(r)
	var buf bytes.Buffer
	if err := pages.ExecuteTemplate(&buf, name, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(buf.Bytes())
}

// render executes a page inside src.Read, so templates see a consistent state.
func render(w http.ResponseWriter, r *http.Request, src Source, name string, data func([]*pipeline.Pipeline, map[int64]*pipeline.Job) (map[string]any, bool)) {
	var buf bytes.Buffer
	var err error
	found := false
	src.Read(func(ps []*pipeline.Pipeline, jobs map[int64]*pipeline.Job) {
		var d map[string]any
		if d, found = data(ps, jobs); found {
			d["User"] = auth.From(r)
			err = pages.ExecuteTemplate(&buf, name, d)
		}
	})
	switch {
	case !found:
		http.Error(w, "not found", http.StatusNotFound)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(buf.Bytes())
	}
}

func short(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return strconv.Itoa(n) + " " + unit + "s"
}

// human formats a duration like "5 seconds" or "2 minutes".
func human(d time.Duration) string {
	switch {
	case d < time.Minute:
		return plural(int(d.Seconds()), "second")
	case d < time.Hour:
		return plural(int(d.Minutes()), "minute")
	case d < 24*time.Hour:
		return plural(int(d.Hours()), "hour")
	}
	return plural(int(d.Hours()/24), "day")
}

func ago(t time.Time) string {
	if time.Since(t) < 5*time.Second {
		return "just now"
	}
	return human(time.Since(t)) + " ago"
}

// clock formats a duration as mm:ss, or hh:mm:ss from one hour.
func clock(d time.Duration) string {
	s := int(d.Round(time.Second).Seconds())
	if s >= 3600 {
		return fmt.Sprintf("%02d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}

// hms formats a duration as hh:mm:ss, like GitLab's job and pipeline lists.
func hms(d time.Duration) string {
	s := int(d.Round(time.Second).Seconds())
	return fmt.Sprintf("%02d:%02d:%02d", s/3600, s/60%60, s%60)
}

// long spells a duration out like GitLab's sidebar: "1 minute 5 seconds".
func long(d time.Duration) string {
	s := int(d.Round(time.Second).Seconds())
	var parts []string
	for _, u := range []struct {
		n    int
		name string
	}{{s / 3600, "hour"}, {s / 60 % 60, "minute"}, {s % 60, "second"}} {
		if u.n > 0 {
			parts = append(parts, plural(u.n, u.name))
		}
	}
	if len(parts) == 0 {
		return "0 seconds"
	}
	return strings.Join(parts, " ")
}

func jobTook(j *pipeline.Job) time.Duration {
	if j.Started.IsZero() {
		return 0
	}
	if j.Finished.IsZero() {
		return time.Since(j.Started)
	}
	return j.Finished.Sub(j.Started)
}

func pipeTook(p *pipeline.Pipeline) time.Duration {
	start, end := p.Span()
	if start.IsZero() {
		return 0
	}
	if end.IsZero() {
		end = time.Now()
	}
	return end.Sub(start)
}

func label(state string) string {
	if state == pipeline.Success {
		return "Passed"
	}
	return strings.ToUpper(state[:1]) + state[1:]
}

func initials(name string) string {
	var out []rune
	for _, f := range strings.Fields(name) {
		out = append(out, []rune(strings.ToUpper(f))[0])
		if len(out) == 2 {
			break
		}
	}
	if len(out) == 0 {
		return "?"
	}
	return string(out)
}

// gi renders an icon from the @gitlab/svgs sprite; class sets size and color, e.g. "s16 gl-fill-current".
func gi(name, class string) template.HTML {
	return template.HTML(`<svg class="gl-icon ` + class + `" aria-hidden="true"><use href="/static/vendor/icons.svg#` + name + `"></use></svg>`)
}

// jobState is the status GitLab shows for a job: an allowed failure is a warning.
func jobState(j *pipeline.Job) string {
	if j.Warning() {
		return "warning"
	}
	return j.State
}

// ciVariant follows GitLab's ci_icon.vue.
func ciVariant(state string) string {
	switch state {
	case pipeline.Success:
		return "success"
	case pipeline.Pending, "warning":
		return "warning"
	case pipeline.Failed:
		return "danger"
	case pipeline.Running:
		return "info"
	}
	return "neutral" // canceled and canceling too, as in GitLab
}

// ciIcon is GitLab's CiIcon: a status icon, linked when href is set, with the label as text or for screen readers.
func ciIcon(state, href string, text bool) template.HTML {
	tag, attr := "span", ""
	if href != "" {
		tag, attr = "a", ` href="`+template.HTMLEscapeString(href)+`"`
	}
	txt := `<span class="gl-sr-only">Status: ` + label(state) + `</span>`
	if text {
		txt = `<span class="gl-ml-2 gl-mr-3 gl-self-center gl-whitespace-nowrap gl-leading-1">` + label(state) + `</span>`
	}
	return template.HTML(`<` + tag + attr + ` class="ci-icon gl-inline-flex gl-items-center gl-text-sm ci-icon-variant-` + ciVariant(state) + `"><span class="ci-icon-gl-icon-wrapper">` +
		string(gi("status_"+strings.Replace(state, pipeline.Canceling, pipeline.Canceled, 1)+"_borderless", "s16 gl-fill-current")) + `</span>` + txt + `</` + tag + `>`)
}

// productLogo is the only branding that differs from GitLab.
const productLogo = template.HTML(`<svg class="product-logo" viewBox="0 0 16 16" width="24" height="24" aria-hidden="true"><path d="M8 1.5l5.6 3.25v6.5L8 14.5l-5.6-3.25v-6.5z" fill="#6b4fbb"/><path d="M5.5 8.2l1.8 1.8 3.3-3.6" fill="none" stroke="#fff" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/></svg>`)

// downstream maps each trigger job to the pipeline it created.
func downstream(ps []*pipeline.Pipeline) map[int64]*pipeline.Pipeline {
	m := map[int64]*pipeline.Pipeline{}
	for _, p := range ps {
		if p.ParentJob != 0 {
			m[p.ParentJob] = p
		}
	}
	return m
}

// upstream is the pipeline whose trigger job created p, if any.
func upstream(p *pipeline.Pipeline, jobs map[int64]*pipeline.Job) *pipeline.Pipeline {
	if j := jobs[p.ParentJob]; j != nil {
		return j.Pipeline
	}
	return nil
}
