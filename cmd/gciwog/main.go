// Command gciwog is a forge-agnostic CI server: it receives forge webhooks, runs
// .gitlab-ci.yml jobs on an unmodified gitlab-runner, reports statuses back and
// serves a web UI.
package main

import (
	"flag"
	"fmt"
	"io/fs"
	"log"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gciwog/internal/api"
	"gciwog/internal/artifacts"
	"gciwog/internal/auth"
	"gciwog/internal/coordinator"
	"gciwog/internal/forge"
	"gciwog/internal/forge/bitbucket"
	"gciwog/internal/forge/forgejo"
	"gciwog/internal/forge/github"
	"gciwog/internal/forge/gogs"
	"gciwog/internal/logger"
	"gciwog/internal/pipeline"
	"gciwog/internal/store"
	"gciwog/internal/ui"
	"github.com/gin-gonic/gin"
)

// version is set at release time with -ldflags "-X main.version=v1.2.3".
var version = "dev"

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	configPath := flag.String("config", "gciwog.yaml", "settings file; optional unless set")
	addr := flag.String("addr", ":8080", "listen address")
	ci := flag.String("ci", ".gitlab-ci.yml", "pipeline file (local mode)")
	repo := flag.String("repo", "", "git URL to build once without a forge (local mode)")
	ref := flag.String("ref", "main", "branch (local mode)")
	sha := flag.String("sha", "", "commit (local mode)")
	flag.Parse()
	if *showVersion {
		fmt.Println("gciwog", version)
		return
	}
	explicit := false
	flag.Visit(func(f *flag.Flag) { explicit = explicit || f.Name == "config" })
	cfg, err := loadConfig(*configPath, explicit)
	if err != nil {
		log.Fatal(err)
	}

	// first returns the yaml value if set, otherwise the named env var.
	first := func(val, env string) string {
		if val != "" {
			return val
		}
		return os.Getenv(env)
	}

	publicURL := strings.TrimSuffix(first(cfg.PublicURL, "PUBLIC_URL"), "/")
	if publicURL == "" {
		publicURL = "http://localhost" + *addr
	}

	if flag.Arg(0) == "runner" {
		// Opening a missing SQLite file would create an empty database the server never reads.
		if !strings.HasPrefix(cfg.Database, "postgres") {
			if _, err := os.Stat(cfg.Database); err != nil {
				log.Fatalf("no database at %s: run from the server's directory or pass its --config", cfg.Database)
			}
		}
		st, err := store.Open(cfg.Database, nil) // runners need no secret_key
		if err != nil {
			log.Fatal(err)
		}
		defer st.Close()
		if err := runnerCmd(st, publicURL, flag.Args()[1:], os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}

	forges := map[string]forge.Forge{}
	forgeURLs := map[string]string{}
	logins := map[string]forge.Login{}
	if appID := first(cfg.GitHub.AppID, "GITHUB_APP_ID"); appID != "" {
		gh, err := github.New(appID, first(cfg.GitHub.AppKey, "GITHUB_APP_KEY"), first(cfg.GitHub.WebhookSecret, "GITHUB_WEBHOOK_SECRET"))
		if err != nil {
			log.Fatal(err)
		}
		forges["github"] = gh
		forgeURLs["github"] = "https://github.com"
		log.Printf("github: webhook at %s/hooks/github", publicURL)
		if id, secret := first(cfg.GitHub.ClientID, "GITHUB_CLIENT_ID"), first(cfg.GitHub.ClientSecret, "GITHUB_CLIENT_SECRET"); id != "" || secret != "" {
			if id == "" || secret == "" {
				log.Fatal("github client_id and client_secret go together")
			}
			gh.EnableLogin(id, secret)
			logins["github"] = gh
			log.Printf("github: sign in with callback URL %s/auth/callback", publicURL)
		}
	}

	if url := first(cfg.Forgejo.URL, "FORGEJO_URL"); url != "" {
		fj, err := forgejo.New(url, first(cfg.Forgejo.WebhookSecret, "FORGEJO_WEBHOOK_SECRET"), first(cfg.Forgejo.Token, "FORGEJO_TOKEN"))
		if err != nil {
			log.Fatal(err)
		}
		forges["forgejo"] = fj
		forgeURLs["forgejo"] = first(cfg.Forgejo.URL, "FORGEJO_URL")
		log.Printf("forgejo: webhook at %s/hooks/forgejo", publicURL)
		if id, secret := first(cfg.Forgejo.ClientID, "FORGEJO_CLIENT_ID"), first(cfg.Forgejo.ClientSecret, "FORGEJO_CLIENT_SECRET"); id != "" || secret != "" {
			if id == "" || secret == "" {
				log.Fatal("forgejo client_id and client_secret go together")
			}
			fj.EnableLogin(id, secret)
			logins["forgejo"] = fj
			log.Printf("forgejo: sign in with callback URL %s/auth/callback", publicURL)
		}
	}

	if url := first(cfg.Gogs.URL, "GOGS_URL"); url != "" {
		gg, err := gogs.New(url, first(cfg.Gogs.WebhookSecret, "GOGS_WEBHOOK_SECRET"), first(cfg.Gogs.Token, "GOGS_TOKEN"))
		if err != nil {
			log.Fatal(err)
		}
		forges["gogs"] = gg
		forgeURLs["gogs"] = first(cfg.Gogs.URL, "GOGS_URL")
		log.Printf("gogs: webhook at %s/hooks/gogs", publicURL)
		if id, secret := first(cfg.Gogs.ClientID, "GOGS_CLIENT_ID"), first(cfg.Gogs.ClientSecret, "GOGS_CLIENT_SECRET"); id != "" || secret != "" {
			if id == "" || secret == "" {
				log.Fatal("gogs client_id and client_secret go together")
			}
			gg.EnableLogin(id, secret)
			logins["gogs"] = gg
			log.Printf("gogs: sign in with callback URL %s/auth/callback", publicURL)
		}
	}

	if token := first(cfg.Bitbucket.Token, "BITBUCKET_TOKEN"); token != "" {
		bb, err := bitbucket.New(first(cfg.Bitbucket.Username, "BITBUCKET_USERNAME"), token, first(cfg.Bitbucket.WebhookSecret, "BITBUCKET_WEBHOOK_SECRET"))
		if err != nil {
			log.Fatal(err)
		}
		forges["bitbucket"] = bb
		forgeURLs["bitbucket"] = "https://bitbucket.org"
		log.Printf("bitbucket: webhook at %s/hooks/bitbucket", publicURL)
		if id, secret := first(cfg.Bitbucket.ClientID, "BITBUCKET_CLIENT_ID"), first(cfg.Bitbucket.ClientSecret, "BITBUCKET_CLIENT_SECRET"); id != "" || secret != "" {
			if id == "" || secret == "" {
				log.Fatal("bitbucket client_id and client_secret go together")
			}
			bb.EnableLogin(id, secret)
			logins["bitbucket"] = bb
			log.Printf("bitbucket: sign in with callback URL %s/auth/callback", publicURL)
		}
	}

	secretKey, err := loadSecretKey(first(cfg.SecretKey, "SECRET_KEY"), first(cfg.SecretKeyFile, "SECRET_KEY_FILE"))
	if err != nil {
		log.Fatal(err)
	}
	if secretKey == nil {
		log.Printf("no secret_key: CI secrets are disabled, plain variables still work")
	}
	st, err := store.Open(cfg.Database, secretKey)
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()
	if err := st.CheckSecretKey(); err != nil {
		log.Fatal(err)
	}
	slog.SetDefault(logger.New(st, logger.ParseLevel(cfg.Logging.Level)))

	a := auth.New(logins, st, cfg.Admins, publicURL)
	envReadOnly, _ := strconv.ParseBool(os.Getenv("READ_ONLY"))
	a.ReadOnly = cfg.ReadOnly || envReadOnly
	switch {
	case a.ReadOnly:
		slog.Info("read-only mode: everyone reads pipelines and jobs, nothing can be changed through the UI or API")
	case !a.Enabled():
		slog.Info("sign in is not set up: running in open mode, all requests are admin")
	case len(cfg.Admins) == 0:
		slog.Warn("no admins in the settings: nobody can manage runners")
	}
	for _, w := range a.AdminWarnings() {
		slog.Warn(w)
	}
	go a.ExpireSessions()
	opts := coordinator.Options{PublicURL: publicURL, ArtifactsDir: cfg.ArtifactsDir, Forges: forges, Store: st}
	switch backend := first(cfg.Artifacts.Backend, "ARTIFACTS_BACKEND"); backend {
	case "", "disk":
	case "s3":
		s3 := cfg.Artifacts.S3
		pathStyle, _ := strconv.ParseBool(os.Getenv("ARTIFACTS_S3_PATH_STYLE"))
		store, err := artifacts.NewS3(artifacts.S3Config{
			Endpoint: first(s3.Endpoint, "ARTIFACTS_S3_ENDPOINT"), Region: first(s3.Region, "AWS_REGION"),
			Bucket: first(s3.Bucket, "ARTIFACTS_S3_BUCKET"), Prefix: first(s3.Prefix, "ARTIFACTS_S3_PREFIX"),
			AccessKey: first(s3.AccessKey, "AWS_ACCESS_KEY_ID"), SecretKey: first(s3.SecretKey, "AWS_SECRET_ACCESS_KEY"),
			PathStyle: s3.PathStyle || pathStyle,
		})
		if err != nil {
			log.Fatal(err)
		}
		opts.Artifacts = store
		slog.Info("artifacts are stored in S3-compatible object storage")
	default:
		log.Fatalf("artifacts backend must be disk or s3, not %q", backend)
	}
	if a.Enabled() {
		opts.CanRead = a.CanRead
	}
	srv, err := coordinator.New(opts)
	if err != nil {
		log.Fatal(err)
	}
	if days := cfg.Retention.RunnerLogDays; days > 0 {
		slog.Info(fmt.Sprintf("runner logs are kept for %d days", days))
		go expireLogs(srv, time.Duration(days)*24*time.Hour)
	}
	if days := cfg.Retention.DeliveryDays; days > 0 {
		slog.Info(fmt.Sprintf("deliveries are kept for %d days", days))
		go expireDeliveries(srv, time.Duration(days)*24*time.Hour)
	}
	if days := cfg.Retention.ServerLogDays; days > 0 {
		slog.Info(fmt.Sprintf("server logs are kept for %d days", days))
		go expireServerLogs(st, time.Duration(days)*24*time.Hour)
	}
	go func() {
		for range time.Tick(time.Minute) {
			srv.FailLostJobs()
		}
	}()
	go func() {
		for ; ; time.Sleep(time.Hour) {
			srv.ExpireArtifacts(time.Now())
		}
	}()

	if *repo != "" {
		data, err := os.ReadFile(*ci)
		if err != nil {
			log.Fatal(err)
		}
		// Local includes and rules:exists see the files next to the pipeline file.
		dir := filepath.Dir(*ci)
		p := &pipeline.Pipeline{CloneURL: *repo, Event: forge.Event{Repo: *repo, Ref: *ref, Sha: *sha, DefaultBranch: *ref}, Created: time.Now(), Ready: true, Source: "push"}
		cfg, err := pipeline.ParseConfig(data, &pipeline.Context{
			Vars:     srv.Predefined(p),
			ReadFile: func(path string) ([]byte, error) { return os.ReadFile(filepath.Join(dir, filepath.FromSlash(path))) },
			ListFiles: func() (files []string, err error) {
				err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
					if err == nil && !d.IsDir() {
						rel, _ := filepath.Rel(dir, path)
						files = append(files, filepath.ToSlash(rel))
					}
					return err
				})
				return files, err
			},
		})
		if err != nil {
			log.Fatal(err)
		}
		p.Apply(cfg)
		if err := srv.Add(p); err != nil {
			log.Fatal(err)
		}
	}

	gin.SetMode(gin.ReleaseMode)
	// No request logger: runners poll every few seconds and would flood the log.
	rt := gin.New()
	rt.Use(gin.Recovery())
	srv.Routes(rt)
	api.Routes(rt, st, srv, a, forgeURLs, version)
	ui.Routes(rt, a, publicURL)
	slog.Info(fmt.Sprintf("listening on %s, UI at %s", *addr, publicURL))
	log.Fatal(http.ListenAndServe(*addr, rt.Handler()))
}

// expireLogs applies the retention now and then every hour.
func expireLogs(srv *coordinator.Server, keep time.Duration) {
	for {
		if err := srv.ExpireLogs(time.Now().Add(-keep)); err != nil {
			slog.Error("log retention", "err", err)
		}
		time.Sleep(time.Hour)
	}
}

func expireDeliveries(srv *coordinator.Server, keep time.Duration) {
	for {
		if err := srv.ExpireDeliveries(time.Now().Add(-keep)); err != nil {
			slog.Error("delivery retention", "err", err)
		}
		time.Sleep(time.Hour)
	}
}

func expireServerLogs(st *store.Store, keep time.Duration) {
	for {
		if err := st.ExpireServerLogs(time.Now().Add(-keep)); err != nil {
			slog.Error("server log retention", "err", err)
		}
		time.Sleep(time.Hour)
	}
}
