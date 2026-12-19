package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"gciwog/internal/store"
)

const runnerUsage = `usage:
  gciwog [--config file] runner create --name NAME [--tags a,b] [--run-untagged]
  gciwog [--config file] runner list
  gciwog [--config file] runner delete [--force] ID`

// runnerCmd manages runners straight in the database, so it works on a read-only instance.
// A running server sees a new or deleted runner at once.
func runnerCmd(st *store.Store, publicURL string, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(runnerUsage)
	}
	switch args[0] {
	case "create":
		fs := flag.NewFlagSet("runner create", flag.ContinueOnError)
		fs.SetOutput(out)
		name := fs.String("name", "", "runner name")
		tagList := fs.String("tags", "", "comma-separated tags")
		untagged := fs.Bool("run-untagged", false, "also run jobs without tags")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() > 0 {
			return fmt.Errorf("unexpected arguments: %v\n%s", fs.Args(), runnerUsage)
		}
		var tags []string
		for _, t := range strings.Split(*tagList, ",") {
			if t = strings.TrimSpace(t); t != "" && !slices.Contains(tags, t) {
				tags = append(tags, t)
			}
		}
		switch {
		case strings.TrimSpace(*name) == "":
			return errors.New("a runner needs --name")
		case len(tags) == 0 && !*untagged:
			return errors.New("a runner without --tags needs --run-untagged, or it never gets a job")
		}
		r, token, err := st.CreateRunner(strings.TrimSpace(*name), tags, *untagged)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Runner %d created. Register it on the runner machine; the token is not shown again:\n\n", r.ID)
		fmt.Fprintf(out, "gitlab-runner register --non-interactive --url %s --token %s --executor docker --docker-image alpine:latest --name %s\n", publicURL, token, r.Name)
	case "list":
		if len(args) != 1 {
			return errors.New(runnerUsage)
		}
		rs, err := st.Runners()
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%-5s %-24s %-24s %s\n", "ID", "NAME", "TAGS", "LAST CONTACT")
		for _, r := range rs {
			tags := strings.Join(r.Tags, ",")
			if r.RunUntagged {
				tags = strings.TrimPrefix(tags+",(untagged)", ",")
			}
			contact := "never"
			if !r.Contacted.IsZero() {
				contact = r.Contacted.Format(time.RFC3339)
			}
			fmt.Fprintf(out, "%-5d %-24s %-24s %s\n", r.ID, r.Name, tags, contact)
		}
	case "delete":
		fs := flag.NewFlagSet("runner delete", flag.ContinueOnError)
		fs.SetOutput(out)
		force := fs.Bool("force", false, "delete it even while it runs jobs")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New(runnerUsage)
		}
		id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
		if err != nil {
			return fmt.Errorf("runner ID: %w", err)
		}
		running, err := st.RunningJobs()
		if err != nil {
			return err
		}
		if jobs := running[id]; len(jobs) > 0 {
			ids := make([]string, len(jobs))
			for i, j := range jobs {
				ids[i] = "#" + strconv.FormatInt(j, 10)
			}
			if !*force {
				return fmt.Errorf("runner %d is running jobs %s; they would keep running to the end, but no new job would start on it. Pass --force to delete it anyway", id, strings.Join(ids, ", "))
			}
			fmt.Fprintf(out, "Warning: runner %d is running jobs %s; they keep running to the end.\n", id, strings.Join(ids, ", "))
		}
		if err := st.DeleteRunner(id); errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("no runner %d", id)
		} else if err != nil {
			return err
		}
		fmt.Fprintf(out, "Runner %d deleted.\n", id)
	default:
		return errors.New(runnerUsage)
	}
	return nil
}
