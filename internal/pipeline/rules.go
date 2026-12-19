package pipeline

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// decodeVars reads a variables: block. Values may be scalars or {value, description, options, expand}.
func decodeVars(n *yaml.Node) (map[string]string, error) {
	vs, err := formVars(n)
	out := map[string]string{}
	for _, v := range vs {
		out[v.Key] = v.Value
	}
	return out, err
}

// FormVar is a variable in its long form, as the run pipeline form shows it.
type FormVar struct {
	Key, Value, Description string
	Options                 []string
	Raw                     bool // expand: false
}

var varKeys = []string{"value", "description", "options", "expand"}

// formVars reads a variables: block in file order, checking the long form.
func formVars(n *yaml.Node) ([]FormVar, error) {
	if n == nil || n.Tag == "!!null" {
		return nil, nil
	}
	if n.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("line %d: variables must be a mapping", n.Line)
	}
	var out []FormVar
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i].Value, n.Content[i+1]
		switch v.Kind {
		case yaml.ScalarNode:
			out = append(out, FormVar{Key: k, Value: v.Value})
		case yaml.MappingNode:
			if bad := unsupported(v, varKeys); len(bad) > 0 {
				return nil, supportedErr("variable "+k, bad, varKeys)
			}
			f := FormVar{Key: k}
			if x := mapGet(v, "value"); x != nil {
				f.Value = x.Value // absent: only a description, a variable to fill in when running manually
			}
			if x := mapGet(v, "description"); x != nil {
				f.Description = x.Value
			}
			if x := mapGet(v, "expand"); x != nil {
				if x.Value != "true" && x.Value != "false" {
					return nil, fmt.Errorf("line %d: variable %s: expand must be true or false", x.Line, k)
				}
				f.Raw = x.Value == "false"
			}
			if x := mapGet(v, "options"); x != nil {
				opts, ok := scalars(x)
				if !ok || x.Kind != yaml.SequenceNode {
					return nil, fmt.Errorf("line %d: variable %s: options must be a list of values", x.Line, k)
				}
				if !slices.Contains(opts, f.Value) {
					return nil, fmt.Errorf("line %d: variable %s: value %q must be one of its options", x.Line, k, f.Value)
				}
				f.Options = opts
			}
			out = append(out, f)
		default:
			return nil, fmt.Errorf("line %d: variable %s must be a string", v.Line, k)
		}
	}
	return out, nil
}

// rawKeys lists the variables of a variables: block that set expand: false.
func rawKeys(n *yaml.Node) map[string]bool {
	vs, _ := formVars(n)
	out := map[string]bool{}
	for _, v := range vs {
		if v.Raw {
			out[v.Key] = true
		}
	}
	return out
}

var varRef = regexp.MustCompile(`\$\$|\$\{(\w+)\}|\$(\w+)`)

// Expand is expand for the coordinator, which expands id_tokens audiences with the job's variables.
func Expand(s string, vars map[string]string) string { return expand(s, vars) }

// ExpandKnown replaces only the references vars defines, once: unknown ones and $$ stay as written, for the job that gets the value to resolve.
func ExpandKnown(s string, vars map[string]string) string {
	return varRef.ReplaceAllStringFunc(s, func(m string) string {
		if v, ok := vars[strings.Trim(m, "${}")]; ok && m != "$$" {
			return v
		}
		return m
	})
}

// expand replaces $VAR and ${VAR} with their values, which may refer to other variables.
func expand(s string, vars map[string]string) string {
	for range 10 {
		if !strings.Contains(s, "$") {
			break
		}
		next := varRef.ReplaceAllStringFunc(s, func(m string) string {
			if m == "$$" {
				return "\x00"
			}
			name := strings.Trim(m, "${}")
			return vars[name]
		})
		if next == s {
			break
		}
		s = next
	}
	return strings.ReplaceAll(s, "\x00", "$")
}

// rule is the outcome of the rules: entry that matched.
type rule struct {
	When         string
	StartIn      *yaml.Node
	AllowFailure *bool
	Variables    map[string]string
	node         *yaml.Node // the rule that matched, for keys only some callers know
}

var (
	ruleKeys         = []string{"if", "changes", "exists", "when", "start_in", "allow_failure", "variables"}
	workflowRuleKeys = []string{"if", "changes", "exists", "when", "variables", "auto_cancel"}
)

// matchRules returns the first rule whose clauses all hold; none means the job (or include) is left out.
func matchRules(n *yaml.Node, vars map[string]string, ctx *Context, keys []string) (bool, rule, error) {
	if n.Kind != yaml.SequenceNode {
		return false, rule{}, fmt.Errorf("line %d: rules must be a list", n.Line)
	}
	for _, r := range flatSeq(n) {
		if r.Kind != yaml.MappingNode {
			return false, rule{}, fmt.Errorf("line %d: each rule must be a mapping", r.Line)
		}
		if bad := unsupported(r, keys); len(bad) > 0 {
			return false, rule{}, supportedErr("rules", bad, keys)
		}
		if c := mapGet(r, "if"); c != nil {
			ok, err := evalIf(c.Value, vars)
			if err != nil {
				return false, rule{}, err
			}
			if !ok {
				continue
			}
		}
		if c := mapGet(r, "changes"); c != nil {
			ok, err := changed(c, vars, ctx)
			if err != nil {
				return false, rule{}, err
			}
			if !ok {
				continue
			}
		}
		if c := mapGet(r, "exists"); c != nil {
			if p := mapGet(c, "paths"); p != nil {
				c = p
			}
			globs, ok := scalars(c)
			if !ok {
				return false, rule{}, fmt.Errorf("line %d: exists must be a list of paths", c.Line)
			}
			found, err := exists(globs, vars, ctx)
			if err != nil {
				return false, rule{}, err
			}
			if !found {
				continue
			}
		}
		out := rule{node: r}
		if w := mapGet(r, "when"); w != nil {
			out.When = w.Value
		}
		out.StartIn = mapGet(r, "start_in")
		if a := mapGet(r, "allow_failure"); a != nil {
			var b bool
			if err := a.Decode(&b); err != nil {
				return false, rule{}, fmt.Errorf("line %d: allow_failure in rules must be true or false", a.Line)
			}
			out.AllowFailure = &b
		}
		vs, err := decodeVars(mapGet(r, "variables"))
		if err != nil {
			return false, rule{}, err
		}
		out.Variables = vs
		return true, out, nil
	}
	return false, rule{}, nil
}

// flatSeq flattens nested lists, which !reference produces inside rules and scripts.
func flatSeq(n *yaml.Node) []*yaml.Node {
	var out []*yaml.Node
	for _, c := range n.Content {
		if c.Kind == yaml.SequenceNode {
			out = append(out, flatSeq(c)...)
		} else {
			out = append(out, c)
		}
	}
	return out
}

// changed evaluates rules:changes and only:changes: a list of globs, or {paths, compare_to}.
func changed(c *yaml.Node, vars map[string]string, ctx *Context) (bool, error) {
	compareTo := ""
	if p := mapGet(c, "paths"); p != nil {
		if bad := unsupported(c, []string{"paths", "compare_to"}); len(bad) > 0 {
			return false, supportedErr("changes", bad, []string{"paths", "compare_to"})
		}
		if ct := mapGet(c, "compare_to"); ct != nil {
			compareTo = expand(ct.Value, vars)
		}
		c = p
	}
	globs, ok := scalars(c)
	if !ok {
		return false, fmt.Errorf("line %d: changes must be a list of paths", c.Line)
	}
	if ctx.Changes == nil {
		return false, fmt.Errorf("changes: the changed files are not available here")
	}
	if ctx.changes == nil {
		ctx.changes = map[string]changeSet{}
	}
	cs, cached := ctx.changes[compareTo]
	if !cached {
		files, all, err := ctx.Changes(compareTo)
		if err != nil {
			return false, fmt.Errorf("changes: %w", err)
		}
		cs = changeSet{files, all}
		ctx.changes[compareTo] = cs
	}
	if cs.all {
		return true, nil
	}
	for _, g := range globs {
		re, err := globRe(strings.TrimPrefix(expand(g, vars), "/"))
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(cs.files, re.MatchString) {
			return true, nil
		}
	}
	return false, nil
}

type changeSet struct {
	files []string
	all   bool
}

func exists(globs []string, vars map[string]string, ctx *Context) (bool, error) {
	files, err := ctx.list()
	if err != nil {
		return false, fmt.Errorf("rules:exists: %w", err)
	}
	for _, g := range globs {
		re, err := globRe(strings.TrimPrefix(expand(g, vars), "/"))
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(files, re.MatchString) {
			return true, nil
		}
	}
	return false, nil
}

// globRe translates a path glob as GitLab matches it (fnmatch with PATHNAME, DOTMATCH and EXTGLOB):
// * and ? stay inside a directory, **/ spans directories, {a,b} is alternation.
func globRe(g string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	braces := 0
	for i := 0; i < len(g); i++ {
		switch c := g[i]; c {
		case '*':
			if strings.HasPrefix(g[i:], "**/") {
				b.WriteString("(?:.*/)?")
				i += 2
			} else {
				b.WriteString("[^/]*")
				for i+1 < len(g) && g[i+1] == '*' {
					i++
				}
			}
		case '?':
			b.WriteString("[^/]")
		case '{':
			braces++
			b.WriteString("(?:")
		case '}':
			if braces == 0 {
				b.WriteString(`\}`)
				break
			}
			braces--
			b.WriteString(")")
		case ',':
			if braces > 0 {
				b.WriteString("|")
			} else {
				b.WriteString(",")
			}
		case '[':
			end := strings.IndexByte(g[i+1:], ']')
			if end < 0 {
				b.WriteString(`\[`)
				break
			}
			class := g[i+1 : i+1+end]
			if strings.HasPrefix(class, "!") {
				class = "^" + class[1:]
			}
			b.WriteString("[" + class + "]")
			i += end + 1
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, fmt.Errorf("glob %q: %w", g, err)
	}
	return re, nil
}

// Expressions of rules:if, as GitLab defines them: $VAR, 'string', "string", /regex/flags, null,
// == != =~ !~, unary !, && (binds tighter) and ||, and parentheses.

type token struct {
	kind string // var, str, re, null, op
	text string
}

var lexeme = regexp.MustCompile(`^(?:\$\{(\w+)\}|\$(\w+)|"([^"]*)"|'([^']*)'|/((?:\\.|[^/\\])*)/([ismx]*)|(null)\b|(==|!=|=~|!~|&&|\|\||\(|\)|!))`)

func lex(s string) ([]token, error) {
	var out []token
	for s = strings.TrimSpace(s); s != ""; s = strings.TrimSpace(s) {
		m := lexeme.FindStringSubmatch(s)
		if m == nil {
			return nil, fmt.Errorf("cannot read %q", s)
		}
		switch {
		case m[1] != "" || m[2] != "":
			out = append(out, token{"var", m[1] + m[2]})
		case strings.HasPrefix(m[0], `"`) || strings.HasPrefix(m[0], "'"):
			out = append(out, token{"str", m[3] + m[4]})
		case strings.HasPrefix(m[0], "/"):
			out = append(out, token{"re", reFlags(m[6]) + strings.ReplaceAll(m[5], `\/`, "/")})
		case m[7] != "":
			out = append(out, token{"null", ""})
		default:
			out = append(out, token{"op", m[8]})
		}
		s = s[len(m[0]):]
	}
	return out, nil
}

func reFlags(f string) string {
	f = strings.NewReplacer("m", "s", "x", "").Replace(f) // Ruby's m is "dot matches newline"
	if f == "" {
		return ""
	}
	return "(?" + f + ")"
}

type exprParser struct {
	toks []token
	pos  int
	vars map[string]string
}

// value is nil for an undefined variable or null, a string, a *regexp.Regexp or a bool.
type value = any

func truthy(v value) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case bool:
		return x
	}
	return true
}

func (p *exprParser) peek() string {
	if p.pos < len(p.toks) && p.toks[p.pos].kind == "op" {
		return p.toks[p.pos].text
	}
	return ""
}

func (p *exprParser) or() (value, error) {
	l, err := p.and()
	for err == nil && p.peek() == "||" {
		p.pos++
		var r value
		if r, err = p.and(); err == nil {
			l = truthy(l) || truthy(r)
		}
	}
	return l, err
}

func (p *exprParser) and() (value, error) {
	l, err := p.cmp()
	for err == nil && p.peek() == "&&" {
		p.pos++
		var r value
		if r, err = p.cmp(); err == nil {
			l = truthy(l) && truthy(r)
		}
	}
	return l, err
}

func (p *exprParser) cmp() (value, error) {
	l, err := p.primary()
	if err != nil {
		return nil, err
	}
	op := p.peek()
	if op != "==" && op != "!=" && op != "=~" && op != "!~" {
		return l, nil
	}
	p.pos++
	r, err := p.primary()
	if err != nil {
		return nil, err
	}
	switch op {
	case "==", "!=":
		eq := fmt.Sprint(l) == fmt.Sprint(r) && (l == nil) == (r == nil)
		return eq == (op == "=="), nil
	}
	re, ok := r.(*regexp.Regexp)
	if s, isStr := r.(string); isStr {
		// A variable may hold a /pattern/; any other string is a pattern by itself.
		pattern := s
		if toks, err := lex(s); err == nil && len(toks) == 1 && toks[0].kind == "re" {
			pattern = toks[0].text
		}
		var err error
		if re, err = regexp.Compile(pattern); err != nil {
			return nil, err
		}
		ok = true
	}
	if !ok {
		return nil, fmt.Errorf("%s needs a /regex/ on its right", op)
	}
	s, isStr := l.(string)
	match := isStr && re.MatchString(s)
	return match == (op == "=~"), nil
}

func (p *exprParser) primary() (value, error) {
	if p.pos >= len(p.toks) {
		return nil, fmt.Errorf("expression ends too early")
	}
	t := p.toks[p.pos]
	p.pos++
	switch t.kind {
	case "var":
		if v, ok := p.vars[t.text]; ok {
			return expand(v, p.vars), nil
		}
		return nil, nil
	case "str":
		return t.text, nil
	case "null":
		return nil, nil
	case "re":
		return regexp.Compile(t.text)
	}
	if t.text == "!" {
		v, err := p.primary()
		return !truthy(v), err
	}
	if t.text == "(" {
		v, err := p.or()
		if err != nil {
			return nil, err
		}
		if p.peek() != ")" {
			return nil, fmt.Errorf("missing )")
		}
		p.pos++
		return v, nil
	}
	return nil, fmt.Errorf("unexpected %s", t.text)
}

func evalIf(expr string, vars map[string]string) (bool, error) {
	toks, err := lex(expr)
	if err != nil {
		return false, fmt.Errorf("rules if %q: %w", expr, err)
	}
	p := &exprParser{toks: toks, vars: vars}
	v, err := p.or()
	if err == nil && p.pos != len(toks) {
		err = fmt.Errorf("unexpected %s", toks[p.pos].text)
	}
	if err != nil {
		return false, fmt.Errorf("rules if %q: %w", expr, err)
	}
	return truthy(v), nil
}
