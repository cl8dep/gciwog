package coordinator

import (
	"errors"
	"testing"

	"gciwog/internal/forge"
)

type filesForge struct {
	forge.Forge
	files map[string]string
}

func (f filesForge) ReadFile(_ forge.Event, path string) ([]byte, error) {
	if data, ok := f.files[path]; ok {
		return []byte(data), nil
	}
	return nil, forge.ErrNotFound
}

func TestReadConfigLookupOrder(t *testing.T) {
	ev := forge.Event{Repo: "r"}
	cases := []struct {
		name  string
		files map[string]string
		path  string
		want  string
	}{
		{"legacy only", map[string]string{".gitlab-ci.yml": "legacy"}, ".gitlab-ci.yml", "legacy"},
		{"folder yml", map[string]string{"gciwog/pipeline.yml": "yml"}, "gciwog/pipeline.yml", "yml"},
		{"folder yaml", map[string]string{"gciwog/pipeline.yaml": "yaml"}, "gciwog/pipeline.yaml", "yaml"},
		{"both yml and yaml", map[string]string{"gciwog/pipeline.yml": "yml", "gciwog/pipeline.yaml": "yaml"}, "gciwog/pipeline.yml", "yml"},
		{"folder wins over legacy", map[string]string{"gciwog/pipeline.yml": "yml", ".gitlab-ci.yml": "legacy"}, "gciwog/pipeline.yml", "yml"},
	}
	for _, c := range cases {
		data, path, err := readConfig(filesForge{files: c.files}, ev)
		if err != nil || string(data) != c.want || path != c.path {
			t.Errorf("%s: got %q from %q, err %v; want %q from %q", c.name, data, path, err, c.want, c.path)
		}
	}
}

func TestReadConfigNone(t *testing.T) {
	_, _, err := readConfig(filesForge{}, forge.Event{Repo: "r"})
	if !errors.Is(err, forge.ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
}
