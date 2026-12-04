package pipeline

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// spec:inputs, as GitLab defines it: a header document declares the inputs, and the config
// uses them as $[[ inputs.name ]], optionally through functions: $[[ inputs.name | truncate(0,8) ]].

var inputKeys = []string{"default", "type", "options", "regex", "description"}

// resolveInputs checks the given inputs against the header and fills in the defaults.
func resolveInputs(header, given *yaml.Node) (map[string]*yaml.Node, error) {
	if bad := unsupported(header, []string{"spec"}); len(bad) > 0 {
		return nil, supportedErr("header", bad, []string{"spec"})
	}
	spec := mapGet(header, "spec")
	if spec == nil || spec.Kind != yaml.MappingNode || len(unsupported(spec, []string{"inputs"})) > 0 {
		return nil, fmt.Errorf("the header must be spec: {inputs: ...}")
	}
	declared := mapGet(spec, "inputs")
	if declared == nil {
		declared = newMap()
	}
	if given != nil {
		if given.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("inputs must be a mapping")
		}
		for i := 0; i < len(given.Content); i += 2 {
			if mapGet(declared, given.Content[i].Value) == nil {
				return nil, fmt.Errorf("unknown input %s", given.Content[i].Value)
			}
		}
	}
	values := map[string]*yaml.Node{}
	for i := 0; i+1 < len(declared.Content); i += 2 {
		name, def := declared.Content[i].Value, declared.Content[i+1]
		if def.Kind == yaml.ScalarNode && def.Value == "" {
			def = newMap() // "name:" with nothing: a required string
		}
		if def.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("input %s: expected a mapping", name)
		}
		if bad := unsupported(def, inputKeys); len(bad) > 0 {
			return nil, supportedErr("input "+name, bad, inputKeys)
		}
		v := mapGet(given, name)
		if v == nil {
			v = mapGet(def, "default")
		}
		if v == nil {
			return nil, fmt.Errorf("input %s is required", name)
		}
		typ := "string"
		if t := mapGet(def, "type"); t != nil {
			typ = t.Value
		}
		ok := false
		switch typ {
		case "string":
			ok = v.Kind == yaml.ScalarNode
		case "number":
			ok = v.Kind == yaml.ScalarNode && (v.Tag == "!!int" || v.Tag == "!!float")
		case "boolean":
			ok = v.Kind == yaml.ScalarNode && v.Tag == "!!bool"
		case "array":
			ok = v.Kind == yaml.SequenceNode
		default:
			return nil, fmt.Errorf("input %s: type %s is not one of string, number, boolean, array", name, typ)
		}
		if !ok {
			return nil, fmt.Errorf("input %s: %q is not a %s", name, v.Value, typ)
		}
		if opts := mapGet(def, "options"); opts != nil {
			list, _ := scalars(opts)
			if !slices.Contains(list, v.Value) {
				return nil, fmt.Errorf("input %s: %q is not one of %s", name, v.Value, strings.Join(list, ", "))
			}
		}
		if re := mapGet(def, "regex"); re != nil {
			rx, err := regexp.Compile(strings.TrimSuffix(strings.TrimPrefix(re.Value, "/"), "/"))
			if err != nil {
				return nil, fmt.Errorf("input %s: regex: %w", name, err)
			}
			if !rx.MatchString(v.Value) {
				return nil, fmt.Errorf("input %s: %q does not match %s", name, v.Value, re.Value)
			}
		}
		values[name] = v
	}
	return values, nil
}

var inputRef = regexp.MustCompile(`\$\[\[\s*inputs\.([\w-]+)\s*((?:\|\s*\w+(?:\([^)]*\))?\s*)*)\]\]`)

// interpolate replaces $[[ inputs.name ]] in keys and values. A value that is only a reference
// takes the input as is, so arrays, numbers and booleans keep their type.
func interpolate(n *yaml.Node, values map[string]*yaml.Node, vars map[string]string) (*yaml.Node, error) {
	switch n.Kind {
	case yaml.ScalarNode:
		if !strings.Contains(n.Value, "$[[") {
			return n, nil
		}
		if m := inputRef.FindStringSubmatch(n.Value); m != nil && m[0] == n.Value && strings.TrimSpace(m[2]) == "" {
			v := values[m[1]]
			if v == nil {
				return nil, fmt.Errorf("line %d: unknown input %s", n.Line, m[1])
			}
			return v, nil
		}
		var err error
		out := *n
		out.Tag = "!!str"
		out.Value = inputRef.ReplaceAllStringFunc(n.Value, func(ref string) string {
			m := inputRef.FindStringSubmatch(ref)
			v := values[m[1]]
			switch {
			case err != nil:
				return ""
			case v == nil:
				err = fmt.Errorf("line %d: unknown input %s", n.Line, m[1])
				return ""
			case v.Kind != yaml.ScalarNode:
				err = fmt.Errorf("line %d: input %s is an array and cannot be part of a string", n.Line, m[1])
				return ""
			}
			s := v.Value
			for _, f := range strings.Split(m[2], "|")[1:] {
				if s, err = inputFunc(strings.TrimSpace(f), s, vars); err != nil {
					err = fmt.Errorf("line %d: %w", n.Line, err)
					return ""
				}
			}
			return s
		})
		if strings.Contains(out.Value, "$[[") && err == nil {
			err = fmt.Errorf("line %d: cannot read %q", n.Line, n.Value)
		}
		return &out, err
	case yaml.MappingNode, yaml.SequenceNode:
		out := *n
		out.Content = make([]*yaml.Node, len(n.Content))
		for i, c := range n.Content {
			r, err := interpolate(c, values, vars)
			if err != nil {
				return nil, err
			}
			out.Content[i] = r
		}
		return &out, nil
	}
	return n, nil
}

var truncateArgs = regexp.MustCompile(`^truncate\(\s*(\d+)\s*,\s*(\d+)\s*\)$`)

func inputFunc(f, s string, vars map[string]string) (string, error) {
	switch {
	case f == "expand_vars":
		return expand(s, vars), nil
	case f == "posix_escape":
		return posixEscape(s), nil
	case truncateArgs.MatchString(f):
		m := truncateArgs.FindStringSubmatch(f)
		off, _ := strconv.Atoi(m[1])
		n, _ := strconv.Atoi(m[2])
		r := []rune(s)
		off = min(off, len(r))
		return string(r[off:min(off+n, len(r))]), nil
	}
	return "", fmt.Errorf("unknown input function %s (supported: expand_vars, truncate(offset,length), posix_escape)", f)
}

var shellSpecial = regexp.MustCompile(`([^A-Za-z0-9_\-.,:+/@\n])`)

// posixEscape is Ruby's Shellwords.escape, which GitLab uses.
func posixEscape(s string) string {
	if s == "" {
		return "''"
	}
	return strings.ReplaceAll(shellSpecial.ReplaceAllString(s, `\$1`), "\n", "'\n'")
}
