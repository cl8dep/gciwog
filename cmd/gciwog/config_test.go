package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) string {
		p := filepath.Join(dir, "c.yaml")
		os.WriteFile(p, []byte(body), 0o600)
		return p
	}

	c, err := loadConfig(filepath.Join(dir, "missing.yaml"), false)
	if err != nil || c.Database != "data/gciwog.db" || c.Retention.RunnerLogDays != 30 {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	if _, err := loadConfig(filepath.Join(dir, "missing.yaml"), true); err == nil {
		t.Fatal("an explicit missing file must fail")
	}

	c, err = loadConfig(write("database: /tmp/x.db\nretention:\n  runner_log_days: 7\n"), true)
	if err != nil || c.Database != "/tmp/x.db" || c.Retention.RunnerLogDays != 7 {
		t.Fatalf("file: %+v %v", c, err)
	}
	c, err = loadConfig(write("retention:\n  runner_log_days: 0\n"), true)
	if err != nil || c.Database != "data/gciwog.db" || c.Retention.RunnerLogDays != 0 {
		t.Fatalf("partial file keeps defaults: %+v %v", c, err)
	}
	if _, err := loadConfig(write(""), true); err != nil {
		t.Fatalf("empty file: %v", err)
	}

	for body, want := range map[string]string{
		"retention:\n  log_days: 7\n":         "field log_days not found",
		"retention:\n  runner_log_days: -1\n": "runner_log_days",
	} {
		if _, err := loadConfig(write(body), true); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want error containing %q", body, err, want)
		}
	}
}
