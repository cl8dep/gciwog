package main

import (
	"bytes"
	"cmp"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"strings"

	"gciwog/internal/artifacts"
	"gopkg.in/yaml.v3"
)

// config is the server's settings file. Each field falls back to its environment
// variable when empty, so the file and env vars can be mixed freely.
type config struct {
	Database     string `yaml:"database"`
	ArtifactsDir string `yaml:"artifacts_dir"`
	PublicURL    string `yaml:"public_url"`
	// Admins are forge logins that see every pipeline and manage runners, as "forge:login" or, with one forge connected, a bare login.
	Admins []string `yaml:"admins"`
	// ReadOnly makes the UI and API read-only for everyone, to expose a public instance.
	ReadOnly  bool   `yaml:"read_only"`
	SecretKey string `yaml:"secret_key"` // hex-encoded 32-byte key for encrypting CI secrets
	// SecretKeyFile holds the same key in a file, so it can live outside this config.
	SecretKeyFile string `yaml:"secret_key_file"`
	Artifacts     struct {
		Backend string `yaml:"backend"` // a registered engine id; default: disk
		// Each engine's settings sit under its id and are decoded by the engine itself.
		Blocks map[string]yaml.Node `yaml:",inline"`
	} `yaml:"artifacts"`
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
	if b := c.Artifacts.Backend; b != "" && !slices.Contains(artifacts.IDs(), b) {
		return c, fmt.Errorf("%s: artifacts.backend %q is unknown, registered: %s", path, b, strings.Join(artifacts.IDs(), ", "))
	}
	backend := cmp.Or(c.Artifacts.Backend, os.Getenv("ARTIFACTS_BACKEND"), "disk")
	for id := range c.Artifacts.Blocks {
		switch {
		case !slices.Contains(artifacts.IDs(), id):
			return c, fmt.Errorf("%s: unknown key artifacts.%s, backends: %s", path, id, strings.Join(artifacts.IDs(), ", "))
		case id != backend:
			return c, fmt.Errorf("%s: artifacts.%s is set but the backend is %q; set artifacts.backend: %s or remove the block", path, id, backend, id)
		}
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

// loadSecretKey resolves the key that encrypts CI secrets from an inline hex value
// or a file holding it. Neither means secrets are disabled; both is ambiguous.
func loadSecretKey(inline, file string) ([]byte, error) {
	if inline != "" && file != "" {
		return nil, errors.New("set secret_key or secret_key_file, not both")
	}
	raw := inline
	if file != "" {
		info, err := os.Stat(file)
		if err != nil {
			return nil, fmt.Errorf("secret_key_file: %w", err)
		}
		if info.Mode().Perm()&0o077 != 0 {
			slog.Warn(fmt.Sprintf("secret_key_file %s is readable by other users; chmod 600 it", file))
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("secret_key_file: %w", err)
		}
		if raw = strings.TrimSpace(string(data)); raw == "" {
			return nil, fmt.Errorf("secret_key_file %s is empty", file)
		}
	}
	if raw == "" {
		return nil, nil
	}
	key, err := hex.DecodeString(raw)
	if err != nil || len(key) != 32 {
		return nil, errors.New("secret key must be a 64-character hex string (32 bytes); generate one with: openssl rand -hex 32")
	}
	return key, nil
}
