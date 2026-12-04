package pipeline

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"slices"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"
)

// GitLab's CI templates, for include:template. See templates/REVISION and templates/LICENSE.
//
//go:embed templates
var templates embed.FS

// Context is what the parser needs from outside the YAML. Missing functions make the
// keywords that need them fail with a clear error.
type Context struct {
	Vars      map[string]string                 // predefined CI_* variables, for rules
	Variables map[string]string                 // pipeline variables, e.g. from a trigger job: they override the file's
	ReadFile  func(path string) ([]byte, error) // a file of the repo at the pipeline's commit
	ListFiles func() ([]string, error)          // every file of the repo at that commit, for rules:exists and include wildcards
	// ReadProject reads a file of another repo, for include:project; an empty ref is its default branch.
	ReadProject func(project, ref, path string) ([]byte, error)
	// Changes lists the files the push changed, or those changed since compareTo when it is set.
	// all reports that every file counts as changed, as for a new branch.
	Changes func(compareTo string) (files []string, all bool, err error)
	// ReadArtifact reads a file from the artifacts of a job of the parent pipeline, for child pipelines.
	ReadArtifact func(job, path string) ([]byte, error)
	files        []string
	changes      map[string]changeSet
}

func (c *Context) list() ([]string, error) {
	if c.files == nil {
		if c.ListFiles == nil {
			return nil, errors.New("listing the repo's files is not available here")
		}
		files, err := c.ListFiles()
		if err != nil {
			return nil, fmt.Errorf("listing the repo's files: %w", err)
		}
		c.files = append([]string{}, files...) // non-nil, so an empty repo is listed once
	}
	return c.files, nil
}

// Node helpers. Composition never changes a node in place, so nodes can be shared between files and jobs.

func mapGet(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func mapWith(m *yaml.Node, key string, v *yaml.Node) *yaml.Node {
	out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Line: m.Line, Content: slices.Clone(m.Content)}
	for i := 0; i+1 < len(out.Content); i += 2 {
		if out.Content[i].Value == key {
			if v == nil {
				out.Content = slices.Delete(out.Content, i, i+2)
			} else {
				out.Content[i+1] = v
			}
			return out
		}
	}
	if v != nil {
		out.Content = append(out.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
	}
	return out
}

func newMap() *yaml.Node { return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"} }

// flatten expands aliases and << merge keys, which only work inside one file, so files can be merged node by node.
func flatten(n *yaml.Node) *yaml.Node {
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) == 0 {
			return newMap()
		}
		return flatten(n.Content[0])
	case yaml.AliasNode:
		return flatten(n.Alias)
	case yaml.SequenceNode:
		out := *n
		out.Anchor, out.Content = "", nil
		for _, c := range n.Content {
			out.Content = append(out.Content, flatten(c))
		}
		return &out
	case yaml.MappingNode:
		out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Line: n.Line}
		var merges []*yaml.Node
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], flatten(n.Content[i+1])
			if k.Tag == "!!merge" {
				if v.Kind == yaml.SequenceNode {
					merges = append(merges, v.Content...)
				} else {
					merges = append(merges, v)
				}
				continue
			}
			out = mapWith(out, k.Value, v)
		}
		// Explicit keys win over merged ones, and earlier merges over later ones.
		for _, m := range merges {
			for i := 0; i+1 < len(m.Content); i += 2 {
				if mapGet(out, m.Content[i].Value) == nil {
					out = mapWith(out, m.Content[i].Value, m.Content[i+1])
				}
			}
		}
		return out
	}
	out := *n
	out.Anchor = ""
	return &out
}

// deepMerge is GitLab's deep_merge: mappings merge key by key, anything else in over replaces base.
func deepMerge(base, over *yaml.Node) *yaml.Node {
	if base == nil || base.Kind != yaml.MappingNode || over.Kind != yaml.MappingNode {
		return over
	}
	out := base
	for i := 0; i+1 < len(over.Content); i += 2 {
		k := over.Content[i].Value
		out = mapWith(out, k, deepMerge(mapGet(out, k), over.Content[i+1]))
	}
	return out
}

// scalars reads a string or a list of strings.
func scalars(n *yaml.Node) ([]string, bool) {
	switch n.Kind {
	case yaml.ScalarNode:
		return []string{n.Value}, true
	case yaml.SequenceNode:
		var out []string
		for _, c := range n.Content {
			if c.Kind != yaml.ScalarNode {
				return nil, false
			}
			out = append(out, c.Value)
		}
		return out, true
	}
	return nil, false
}

const maxIncludes = 150

type composer struct {
	ctx   *Context
	files int
}

// source is the repo a file comes from, so its local includes read from the same repo.
type source struct{ project, ref string } // empty project: the pipeline's own repo

// compose loads a config file and everything it includes, merged as GitLab does:
// included files in order, then the including file on top. inputs are the values given
// for the file's spec:inputs header.
func (c *composer) compose(data []byte, where string, src source, inputs *yaml.Node) (*yaml.Node, error) {
	if c.files++; c.files > maxIncludes {
		return nil, fmt.Errorf("more than %d included files", maxIncludes)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var docs []*yaml.Node
	for {
		var d yaml.Node
		err := dec.Decode(&d)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", where, err)
		}
		docs = append(docs, &d)
	}
	var header, body *yaml.Node
	switch len(docs) {
	case 0:
		body = newMap()
	case 1:
		body = docs[0]
	case 2:
		header, body = flatten(docs[0]), docs[1]
	default:
		return nil, fmt.Errorf("%s: a config has at most two documents: the spec header and the config", where)
	}
	root := flatten(body)
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: top level must be a mapping", where)
	}
	switch {
	case header != nil:
		values, err := resolveInputs(header, inputs)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", where, err)
		}
		if root, err = interpolate(root, values, c.ctx.Vars); err != nil {
			return nil, fmt.Errorf("%s: %w", where, err)
		}
	case inputs != nil:
		return nil, fmt.Errorf("%s: inputs given, but the file has no spec:inputs header", where)
	}
	inc := mapGet(root, "include")
	if inc == nil {
		return root, nil
	}
	root = mapWith(root, "include", nil)
	items := []*yaml.Node{inc}
	if inc.Kind == yaml.SequenceNode {
		items = inc.Content
	}
	merged := newMap()
	for _, it := range items {
		files, err := c.include(it, where, root, src)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			merged = deepMerge(merged, f)
		}
	}
	return deepMerge(merged, root), nil
}

var includeKeys = []string{"local", "template", "remote", "project", "ref", "file", "artifact", "job", "rules", "inputs"}

// include loads one include: entry; a local wildcard or a project may name several files, and rules may name none.
func (c *composer) include(it *yaml.Node, where string, root *yaml.Node, src source) ([]*yaml.Node, error) {
	kind, target, ref, job := "", "", "", ""
	var files []string
	var inputs *yaml.Node
	switch it.Kind {
	case yaml.ScalarNode:
		kind, target = "local", it.Value
		if strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "http://") {
			kind = "remote"
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(it.Content); i += 2 {
			k, v := it.Content[i].Value, it.Content[i+1]
			switch k {
			case "local", "template", "remote", "project", "artifact":
				kind, target = k, v.Value
			case "ref":
				ref = v.Value
			case "job":
				job = v.Value
			case "file":
				var ok bool
				if files, ok = scalars(v); !ok {
					return nil, fmt.Errorf("%s: include:file must be a path or a list of paths", where)
				}
			case "inputs":
				inputs = v
			case "rules":
				vars := c.vars(root)
				ok, _, err := matchRules(v, vars, c.ctx, ruleKeys)
				if err != nil {
					return nil, fmt.Errorf("%s: include rules: %w", where, err)
				}
				if !ok {
					return nil, nil
				}
			default:
				return nil, fmt.Errorf("%s: include:%s is not supported (supported: %s)", where, k, strings.Join(includeKeys, ", "))
			}
		}
	}
	if target == "" {
		return nil, fmt.Errorf("%s: include entry at line %d names no file", where, it.Line)
	}
	vars := c.vars(root)
	target, ref = expand(target, vars), expand(ref, vars)

	var paths []string
	next := source{} // where the included file's own local includes read from
	switch kind {
	case "project":
		if len(files) == 0 {
			return nil, fmt.Errorf("%s: include:project needs file", where)
		}
		for _, f := range files {
			paths = append(paths, strings.TrimPrefix(expand(f, vars), "/"))
		}
		next = source{target, ref}
	case "artifact":
		if job == "" {
			return nil, fmt.Errorf("%s: include:artifact needs job", where)
		}
		paths = []string{target}
	case "local":
		next = src
		target = strings.TrimPrefix(target, "/")
		if !strings.ContainsAny(target, "*?[{") {
			paths = []string{target}
			break
		}
		if src.project != "" {
			return nil, fmt.Errorf("%s: local wildcards are not supported in files from include:project", where)
		}
		files, err := c.ctx.list()
		if err != nil {
			return nil, fmt.Errorf("%s: include %s: %w", where, target, err)
		}
		re, err := globRe(target)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if re.MatchString(f) && (strings.HasSuffix(f, ".yml") || strings.HasSuffix(f, ".yaml")) {
				paths = append(paths, f)
			}
		}
	default:
		paths = []string{target}
	}

	var out []*yaml.Node
	for _, p := range paths {
		var data []byte
		var err error
		switch kind {
		case "local":
			switch {
			case src.project != "" && c.ctx.ReadProject != nil:
				data, err = c.ctx.ReadProject(src.project, src.ref, p)
			case src.project == "" && c.ctx.ReadFile != nil:
				data, err = c.ctx.ReadFile(p)
			default:
				err = errors.New("local includes are not available here")
			}
		case "project":
			if c.ctx.ReadProject == nil {
				err = errors.New("include:project is not available here")
			} else {
				data, err = c.ctx.ReadProject(target, ref, p)
			}
		case "artifact":
			if c.ctx.ReadArtifact == nil {
				err = errors.New("include:artifact only works in the trigger:include of a child pipeline")
			} else {
				data, err = c.ctx.ReadArtifact(job, p)
			}
		case "template":
			if !fs.ValidPath(p) {
				err = errors.New("invalid template name")
			} else {
				data, err = templates.ReadFile("templates/" + p)
			}
		case "remote":
			data, err = fetchRemote(p)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: include %s %s: %w", where, kind, p, err)
		}
		n, err := c.compose(data, p, next, inputs)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

// vars are what include rules can see: predefined variables and the file's own top-level variables.
func (c *composer) vars(root *yaml.Node) map[string]string {
	v := maps(c.ctx.Vars)
	if top, err := decodeVars(mapGet(root, "variables")); err == nil {
		for k, x := range top {
			v[k] = x
		}
	}
	for k, x := range c.ctx.Variables {
		v[k] = x
	}
	return v
}

func maps(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// remoteClient refuses private and local addresses: whoever can push a config must not reach the server's network.
var remoteClient = &http.Client{
	Timeout: 10 * time.Second,
	Transport: &http.Transport{DialContext: (&net.Dialer{
		Timeout: 5 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, _ := net.SplitHostPort(address)
			ip := net.ParseIP(host)
			if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast() {
				return fmt.Errorf("address %s is not public", host)
			}
			return nil
		},
	}).DialContext},
}

func fetchRemote(url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := remoteClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	return io.ReadAll(io.LimitReader(res.Body, 1<<20))
}

const maxExtends = 11

// resolveExtends merges every job over the jobs it extends, recursively.
func resolveExtends(root *yaml.Node) (*yaml.Node, error) {
	done := map[string]*yaml.Node{}
	var resolve func(name string, depth int) (*yaml.Node, error)
	resolve = func(name string, depth int) (*yaml.Node, error) {
		if n, ok := done[name]; ok {
			return n, nil
		}
		job := mapGet(root, name)
		if job == nil {
			return nil, fmt.Errorf("extends: %s is not defined", name)
		}
		ext := mapGet(job, "extends")
		if ext == nil {
			done[name] = job
			return job, nil
		}
		if depth >= maxExtends {
			return nil, fmt.Errorf("job %s: extends nests more than %d levels or loops", name, maxExtends)
		}
		parents, ok := scalars(ext)
		if !ok {
			return nil, fmt.Errorf("job %s: extends must be a name or a list of names", name)
		}
		base := newMap()
		for _, p := range parents {
			pn, err := resolve(p, depth+1)
			if err != nil {
				return nil, fmt.Errorf("job %s: %w", name, err)
			}
			base = deepMerge(base, pn)
		}
		out := mapWith(deepMerge(base, job), "extends", nil)
		done[name] = out
		return out, nil
	}
	out := root
	for i := 0; i+1 < len(root.Content); i += 2 {
		name, v := root.Content[i].Value, root.Content[i+1]
		if v.Kind != yaml.MappingNode || mapGet(v, "extends") == nil {
			continue
		}
		n, err := resolve(name, 0)
		if err != nil {
			return nil, err
		}
		out = mapWith(out, name, n)
	}
	return out, nil
}

// resolveRefs replaces !reference [job, key, ...] tags with the value they point to.
func resolveRefs(root, n *yaml.Node, depth int) (*yaml.Node, error) {
	if n.Tag == "!reference" {
		if depth > 10 {
			return nil, errors.New("!reference nests more than 10 levels or loops")
		}
		path, ok := scalars(n)
		if !ok || n.Kind != yaml.SequenceNode || len(path) == 0 {
			return nil, fmt.Errorf("line %d: !reference needs a list of keys", n.Line)
		}
		target := root
		for _, p := range path {
			if target = mapGet(target, p); target == nil {
				return nil, fmt.Errorf("line %d: !reference [%s] not found", n.Line, strings.Join(path, ", "))
			}
		}
		return resolveRefs(root, target, depth+1)
	}
	if n.Kind != yaml.MappingNode && n.Kind != yaml.SequenceNode {
		return n, nil
	}
	out := *n
	out.Content = make([]*yaml.Node, len(n.Content))
	for i, c := range n.Content {
		r, err := resolveRefs(root, c, depth)
		if err != nil {
			return nil, err
		}
		out.Content[i] = r
	}
	return &out, nil
}
