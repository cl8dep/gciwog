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
		"retention:\n  log_days: 7\n":             "field log_days not found",
		"retention:\n  runner_log_days: -1\n":     "runner_log_days",
		"artifacts:\n  s3: {bucket: b}\n":         `artifacts.s3 is set but the backend is "disk"`,
		"artifacts:\n  backend: s3\n  disk: {}\n": `artifacts.disk is set but the backend is "s3"`,
		"artifacts:\n  backendd: s3\n":            "unknown key artifacts.backendd",
		"artifacts:\n  backend: ftp\n":            "artifacts.backend",
	} {
		if _, err := loadConfig(write(body), true); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want error containing %q", body, err, want)
		}
	}
}

func TestLoadSecretKey(t *testing.T) {
	hexKey := strings.Repeat("ab", 32)
	dir := t.TempDir()
	file := filepath.Join(dir, "key")
	os.WriteFile(file, []byte(hexKey+"\n"), 0o600)

	if k, err := loadSecretKey("", ""); k != nil || err != nil {
		t.Errorf("none: %v %v, want disabled", k, err)
	}
	if k, err := loadSecretKey(hexKey, ""); err != nil || len(k) != 32 {
		t.Errorf("inline: %v %v", k, err)
	}
	if k, err := loadSecretKey("", file); err != nil || len(k) != 32 || k[0] != 0xab {
		t.Errorf("file with trailing newline: %v %v", k, err)
	}
	if _, err := loadSecretKey(hexKey, file); err == nil {
		t.Error("inline and file together must fail")
	}
	if _, err := loadSecretKey("", filepath.Join(dir, "missing")); err == nil {
		t.Error("missing file must fail")
	}
	for _, bad := range []string{hexKey[:62], hexKey + "ab", strings.Repeat("zz", 32)} {
		if _, err := loadSecretKey(bad, ""); err == nil {
			t.Errorf("%d chars %q must fail", len(bad), bad[:4])
		}
	}
	open := filepath.Join(dir, "open")
	os.WriteFile(open, []byte(hexKey), 0o644)
	if k, err := loadSecretKey("", open); err != nil || len(k) != 32 {
		t.Errorf("a world-readable file still loads, with a warning: %v %v", k, err)
	}
	if _, err := loadSecretKey("", dir); err == nil {
		t.Error("a directory must fail")
	}
	empty := filepath.Join(dir, "empty")
	os.WriteFile(empty, []byte("\n"), 0o600)
	if _, err := loadSecretKey("", empty); err == nil {
		t.Error("empty file must fail")
	}
}
