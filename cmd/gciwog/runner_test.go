package main

import (
	"bytes"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
	"gciwog/internal/store"
)

func TestRunnerCmd(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "ci.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := runnerCmd(st, "https://ci.example.com", args, &out)
		return out.String(), err
	}

	for _, args := range [][]string{{}, {"create"}, {"create", "--name", "x"}, {"delete"}, {"delete", "nope"}, {"delete", "--bogus", "1"}, {"delete", "99"}, {"rename"}, {"list", "--config", "x"}, {"create", "--name", "x", "--run-untagged", "extra"}} {
		if _, err := run(args...); err == nil {
			t.Errorf("runner %v: want an error", args)
		}
	}

	out, err := run("create", "--name", "build-1", "--tags", "docker, linux,docker")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`gitlab-runner register --non-interactive --url https://ci.example.com --token (glrt-\w+) .* --name build-1\n`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no register command in:\n%s", out)
	}
	if r, err := st.RunnerByToken(m[1]); err != nil || r == nil || strings.Join(r.Tags, ",") != "docker,linux" || r.RunUntagged {
		t.Fatalf("the printed token must authenticate the runner with its tags: %+v %v", r, err)
	}

	if out, _ := run("list"); !strings.Contains(out, "build-1") || !strings.Contains(out, "docker,linux") || !strings.Contains(out, "never") {
		t.Errorf("list:\n%s", out)
	}
	// A runner that is running a job is deleted only with --force.
	p := &pipeline.Pipeline{ID: 1, Event: forge.Event{Repo: "acme/app", Ref: "main"}, Created: time.Now()}
	p.Jobs = []*pipeline.Job{{ID: 7, Pipeline: p, Name: "build", State: pipeline.Running, RunnerID: 1}}
	if err := st.InsertPipeline(p); err != nil {
		t.Fatal(err)
	}
	if _, err := run("delete", "1"); err == nil || !strings.Contains(err.Error(), "#7") || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("deleting a busy runner without --force: %v", err)
	}
	if out, err := run("delete", "--force", "1"); err != nil || !strings.Contains(out, "Warning") {
		t.Fatalf("delete --force: %q %v", out, err)
	}
	if r, _ := st.RunnerByToken(m[1]); r != nil {
		t.Error("the deleted runner's token still authenticates")
	}
}

func TestRunnerDeleteStorageError(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "ci.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if err := runnerCmd(st, "https://ci.example.com", []string{"delete", "1"}, &bytes.Buffer{}); err == nil {
		t.Error("delete with the store closed: want an error")
	}
}
