package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"gopkg.in/yaml.v3"
)

// config is the server's settings file. Secrets stay in environment variables.
type config struct {
	Database     string `yaml:"database"`
	ArtifactsDir string `yaml:"artifacts_dir"`
	// Admins are forge logins that see every pipeline and manage runners.
	Admins    []string `yaml:"admins"`
	Retention struct {
		LogsDays int `yaml:"logs_days"` // 0 keeps logs forever
	} `yaml:"retention"`
}

func defaultConfig() config {
	var c config
	c.Database = "data/gciwog.db"
	c.ArtifactsDir = "data/artifacts"
	c.Retention.LogsDays = 30
	return c
}

// loadConfig reads path over the defaults. A missing file is fine unless it was asked for explicitly.
func loadConfig(path string, explicit bool) (config, error) {
	c := defaultConfig()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) && !explicit {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true) // a typo must not silently fall back to a default
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	if c.Database == "" {
		return c, fmt.Errorf("%s: database must not be empty", path)
	}
	if c.ArtifactsDir == "" {
		return c, fmt.Errorf("%s: artifacts_dir must not be empty", path)
	}
	if c.Retention.LogsDays < 0 {
		return c, fmt.Errorf("%s: retention.logs_days must be 0 (keep forever) or more", path)
	}
	return c, nil
}
