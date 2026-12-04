package pipeline

import (
	"fmt"
	"path"
	"strings"

	"gciwog/internal/forge"
)

// release reads a job's release keyword. Values are expanded with the job's variables; a description
// that names a file of the repository is replaced by the file, as GitLab's release step does.
func release(v any, vars map[string]string, ctx *Context) (*forge.Release, error) {
	if v == nil {
		return nil, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("expected a mapping")
	}
	if err := onlyKeys(m, "tag_name", "tag_message", "name", "description", "ref", "assets"); err != nil {
		return nil, err
	}
	str := func(k string) string {
		s, _ := m[k].(string)
		return expand(s, vars)
	}
	r := &forge.Release{TagName: str("tag_name"), TagMessage: str("tag_message"), Name: str("name"),
		Description: str("description"), Ref: str("ref")}
	if r.TagName == "" {
		return nil, fmt.Errorf("tag_name is required")
	}
	if p := descriptionFile(r.Description, vars); p != "" && ctx != nil && ctx.ReadFile != nil {
		if data, err := ctx.ReadFile(p); err == nil {
			r.Description = string(data)
		}
	}
	if a, ok := m["assets"]; ok {
		am, ok := a.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("assets: expected a mapping")
		}
		if err := onlyKeys(am, "links"); err != nil {
			return nil, fmt.Errorf("assets: %w", err)
		}
		links, _ := am["links"].([]any)
		for _, l := range links {
			lm, ok := l.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("assets:links: expected mappings")
			}
			if err := onlyKeys(lm, "name", "url", "link_type"); err != nil {
				return nil, fmt.Errorf("assets:links: %w", err)
			}
			name, _ := lm["name"].(string)
			url, _ := lm["url"].(string)
			if name == "" || url == "" {
				return nil, fmt.Errorf("assets:links: name and url are required")
			}
			r.Links = append(r.Links, forge.ReleaseLink{Name: expand(name, vars), URL: expand(url, vars)})
		}
	}
	return r, nil
}

// descriptionFile returns the repository path a description names, or "" when it is plain text.
func descriptionFile(desc string, vars map[string]string) string {
	if desc == "" || strings.ContainsAny(desc, "\n ") {
		return ""
	}
	if dir := vars["CI_PROJECT_DIR"]; dir != "" {
		desc = strings.TrimPrefix(desc, dir+"/")
	}
	p := path.Clean(desc)
	if path.IsAbs(p) || strings.HasPrefix(p, "../") || p == ".." {
		return ""
	}
	return p
}
