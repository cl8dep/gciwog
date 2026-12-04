package pipeline

import (
	"errors"
	"reflect"
	"testing"

	"gciwog/internal/forge"
)

func TestRelease(t *testing.T) {
	ctx := &Context{
		Vars: map[string]string{"CI_COMMIT_TAG": "v1", "CI_PROJECT_DIR": "/builds/acme/app"},
		ReadFile: func(path string) ([]byte, error) {
			if path == "CHANGELOG.md" {
				return []byte("## v1\n- first"), nil
			}
			return nil, errors.New("not found")
		},
	}
	jobs, err := Parse([]byte(`
from-file:
  script: [x]
  release:
    tag_name: $CI_COMMIT_TAG
    description: $CI_PROJECT_DIR/CHANGELOG.md
    assets:
      links: [{name: Binary $CI_COMMIT_TAG, url: "https://x/$CI_COMMIT_TAG"}]
text:
  script: [x]
  release: {tag_name: v2, description: Notes, tag_message: Second, ref: main}
`), ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []*forge.Release{
		{TagName: "v1", Description: "## v1\n- first", Links: []forge.ReleaseLink{{Name: "Binary v1", URL: "https://x/v1"}}},
		{TagName: "v2", Description: "Notes", TagMessage: "Second", Ref: "main"},
	}
	for i, j := range jobs {
		if !reflect.DeepEqual(j.Spec.Release, want[i]) {
			t.Errorf("%s: got %+v, want %+v", j.Name, j.Spec.Release, want[i])
		}
	}
}
