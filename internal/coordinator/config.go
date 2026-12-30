package coordinator

import (
	"errors"
	"fmt"
	"log/slog"

	"gciwog/internal/forge"
)

// configPaths are tried in order; the gciwog/ folder wins over .gitlab-ci.yml.
var configPaths = []string{"gciwog/pipeline.yml", "gciwog/pipeline.yaml", ConfigPath}

// readConfig returns the pipeline file of ev and the path it came from, or forge.ErrNotFound when the repo has none.
func readConfig(f forge.Forge, ev forge.Event) ([]byte, string, error) {
	for i, path := range configPaths {
		data, err := f.ReadFile(ev, path)
		if errors.Is(err, forge.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, path, err
		}
		if i < len(configPaths)-1 {
			if _, err := f.ReadFile(ev, ConfigPath); err == nil {
				slog.Warn(fmt.Sprintf("%s@%.8s has both %s and %s, using %s", ev.Repo, ev.Sha, path, ConfigPath, path))
			}
		}
		return data, path, nil
	}
	return nil, ConfigPath, forge.ErrNotFound
}
