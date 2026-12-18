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

// config is the server's settings file. Each field falls back to its environment
// variable when empty, so the file and env vars can be mixed freely.
type config struct {
	Database     string `yaml:"database"`
	ArtifactsDir string `yaml:"artifacts_dir"`
	PublicURL    string `yaml:"public_url"`
	// Admins are forge logins that see every pipeline and manage runners.
	Admins  []string `yaml:"admins"`
	Logging struct {
		Level string `yaml:"level"` // debug, info, warn, error; default: info
	} `yaml:"logging"`
	Retention struct {
		RunnerLogDays int `yaml:"runner_log_days"` // 0 keeps forever
		DeliveryDays  int `yaml:"delivery_days"`   // 0 keeps forever
		ServerLogDays int `yaml:"server_log_days"` // 0 keeps forever
	} `yaml:"retention"`
	GitHub    githubConfig    `yaml:"github"`
	Forgejo   forgejoConfig   `yaml:"forgejo"`
	Gogs      gogsConfig      `yaml:"gogs"`
	Bitbucket bitbucketConfig `yaml:"bitbucket"`
}

type githubConfig struct {
	AppID         string `yaml:"app_id"`
	AppKey        string `yaml:"app_key"`
	WebhookSecret string `yaml:"webhook_secret"`
	ClientID      string `yaml:"client_id"`
	ClientSecret  string `yaml:"client_secret"`
}

type forgejoConfig struct {
	URL           string `yaml:"url"`
	WebhookSecret string `yaml:"webhook_secret"`
	Token         string `yaml:"token"`
	ClientID      string `yaml:"client_id"`
	ClientSecret  string `yaml:"client_secret"`
}

type gogsConfig struct {
	URL           string `yaml:"url"`
	WebhookSecret string `yaml:"webhook_secret"`
	Token         string `yaml:"token"`
	ClientID      string `yaml:"client_id"`
	ClientSecret  string `yaml:"client_secret"`
}

type bitbucketConfig struct {
	Token         string `yaml:"token"`
	WebhookSecret string `yaml:"webhook_secret"`
	Username      string `yaml:"username"`
	ClientID      string `yaml:"client_id"`
	ClientSecret  string `yaml:"client_secret"`
}

func defaultConfig() config {
	var c config
	c.Database = "data/gciwog.db"
	c.ArtifactsDir = "data/artifacts"
	c.Logging.Level = "info"
	c.Retention.RunnerLogDays = 30
	c.Retention.DeliveryDays = 30
	c.Retention.ServerLogDays = 30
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
	if c.Retention.RunnerLogDays < 0 {
		return c, fmt.Errorf("%s: retention.runner_log_days must be 0 (keep forever) or more", path)
	}
	if c.Retention.DeliveryDays < 0 {
		return c, fmt.Errorf("%s: retention.delivery_days must be 0 (keep forever) or more", path)
	}
	if c.Retention.ServerLogDays < 0 {
		return c, fmt.Errorf("%s: retention.server_log_days must be 0 (keep forever) or more", path)
	}
	return c, nil
}
