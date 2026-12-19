package pipeline

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// lines is a script: one string, or a list of strings and nested lists (from YAML anchors), as GitLab accepts.
type lines []string

func (l *lines) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		*l = append(*l, n.Value)
	case yaml.SequenceNode:
		for _, c := range n.Content {
			if err := l.UnmarshalYAML(c); err != nil {
				return err
			}
		}
	case yaml.AliasNode:
		return l.UnmarshalYAML(n.Alias)
	case yaml.MappingNode:
		return fmt.Errorf("line %d: script line was read as a key/value pair; quote the line if it contains \": \"", n.Line)
	default:
		return fmt.Errorf("line %d: a script must be a string or a list of strings", n.Line)
	}
	return nil
}

// Keywords this parser implements. Anything else is rejected rather than ignored,
// so a pipeline never passes while skipping what it asked for.
var (
	topKeys = []string{"stages", "variables", "workflow", "default", "image", "services", "cache", "before_script", "after_script"}
	jobKeys = []string{"stage", "image", "services", "before_script", "script", "after_script", "variables", "tags",
		"rules", "only", "except", "when", "start_in", "manual_confirmation", "allow_failure", "needs", "dependencies", "artifacts", "cache", "timeout",
		"environment", "interruptible", "inherit", "parallel", "retry", "trigger", "release", "resource_group", "id_tokens"}
	// A trigger job runs a pipeline instead of a script; defaults do not apply to it.
	triggerKeys = []string{"stage", "trigger", "variables", "rules", "only", "except", "when", "start_in", "manual_confirmation", "allow_failure", "needs",
		"inherit", "parallel", "environment", "interruptible"}
	defaultKeys = []string{"image", "services", "cache", "before_script", "after_script", "artifacts", "tags", "timeout", "retry", "interruptible", "id_tokens"}
)

// unsupported lists the keys of a mapping that are not in allowed.
func unsupported(n *yaml.Node, allowed []string) []string {
	var out []string
	for i := 0; i+1 < len(n.Content); i += 2 {
		if k := n.Content[i].Value; !slices.Contains(allowed, k) {
			out = append(out, k)
		}
	}
	return out
}

func supportedErr(where string, keys, allowed []string) error {
	if where != "" {
		where += ": "
	}
	return fmt.Errorf("%sunsupported keywords: %s (supported: %s)", where, strings.Join(keys, ", "), strings.Join(allowed, ", "))
}

// ErrFiltered means workflow:rules or job rules left nothing to run: no pipeline is created, as in GitLab.
var ErrFiltered = errors.New("no pipeline")

// Parse returns the jobs of a .gitlab-ci.yml; see ParseConfig.
func Parse(data []byte, ctx *Context) ([]*Job, error) {
	c, err := ParseConfig(data, ctx)
	if err != nil {
		return nil, err
	}
	return c.Jobs, nil
}

// FormVariables returns the top-level variables that have a description, which the run pipeline
// form prefills, as GitLab does.
func FormVariables(data []byte, ctx *Context) ([]FormVar, error) {
	root, err := (&composer{ctx: ctx}).compose(data, ".gitlab-ci.yml", source{}, nil)
	if err != nil {
		return nil, err
	}
	vs, err := formVars(mapGet(root, "variables"))
	return slices.DeleteFunc(vs, func(v FormVar) bool { return v.Description == "" }), err
}

var workflowKeys = []string{"rules", "name", "auto_cancel"}

// ParseConfig turns a .gitlab-ci.yml, with its includes, into jobs ordered by stage, keeping file order
// inside a stage, and the workflow settings.
func ParseConfig(data []byte, ctx *Context) (*Config, error) {
	cfg := &Config{}
	if ctx == nil {
		// A push to a branch, so jobs without rules are in.
		ctx = &Context{Vars: map[string]string{"CI_PIPELINE_SOURCE": "push", "CI_COMMIT_BRANCH": "main", "CI_COMMIT_REF_NAME": "main"}}
	}
	root, err := (&composer{ctx: ctx}).compose(data, ".gitlab-ci.yml", source{}, nil)
	if err != nil {
		return nil, err
	}
	if root, err = resolveExtends(root); err != nil {
		return nil, err
	}
	if root, err = resolveRefs(root, root, 0); err != nil {
		return nil, err
	}

	stages := []string{"build", "test", "deploy"}
	if n := mapGet(root, "stages"); n != nil {
		var ok bool
		if stages, ok = scalars(n); !ok {
			return nil, fmt.Errorf("stages must be a list of names")
		}
	}
	stages = append(append([]string{".pre"}, slices.DeleteFunc(stages, func(s string) bool { return s == ".pre" || s == ".post" })...), ".post")

	topVars, err := decodeVars(mapGet(root, "variables"))
	if err != nil {
		return nil, err
	}
	topRaw := rawKeys(mapGet(root, "variables"))
	for k, v := range ctx.Variables {
		topVars[k] = v
		delete(topRaw, k)
	}
	if w := mapGet(root, "workflow"); w != nil {
		if bad := unsupported(w, workflowKeys); len(bad) > 0 {
			return nil, supportedErr("workflow", bad, workflowKeys)
		}
		if err := autoCancel(mapGet(w, "auto_cancel"), &cfg.AutoCancel); err != nil {
			return nil, fmt.Errorf("workflow: %w", err)
		}
		if r := mapGet(w, "rules"); r != nil {
			ok, rl, err := matchRules(r, merged(ctx.Vars, literal(topVars, topRaw)), ctx, workflowRuleKeys)
			if err != nil {
				return nil, fmt.Errorf("workflow: %w", err)
			}
			if !ok || rl.When == "never" {
				return nil, fmt.Errorf("%w: workflow:rules exclude it", ErrFiltered)
			}
			for k, v := range rl.Variables {
				topVars[k] = v
				delete(topRaw, k)
			}
			if err := autoCancel(mapGet(rl.node, "auto_cancel"), &cfg.AutoCancel); err != nil {
				return nil, fmt.Errorf("workflow: rules: %w", err)
			}
		}
		if n := mapGet(w, "name"); n != nil {
			cfg.Name = expand(n.Value, merged(ctx.Vars, literal(topVars, topRaw)))
		}
	}

	def := mapGet(root, "default")
	if def == nil {
		def = newMap()
	}
	if def.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("default must be a mapping")
	}
	if bad := unsupported(def, defaultKeys); len(bad) > 0 {
		return nil, supportedErr("default", bad, defaultKeys)
	}
	// Top-level image, services, ... are the older spelling of default:.
	for _, k := range []string{"image", "services", "cache", "before_script", "after_script"} {
		if v := mapGet(root, k); v != nil && mapGet(def, k) == nil {
			def = mapWith(def, k, v)
		}
	}

	byStage := map[string][]*Job{}
	for i := 0; i+1 < len(root.Content); i += 2 {
		name, node := root.Content[i].Value, root.Content[i+1]
		if slices.Contains(topKeys, name) || strings.HasPrefix(name, ".") {
			continue
		}
		if node.Kind != yaml.MappingNode {
			return nil, supportedErr("top level", []string{name}, topKeys)
		}
		insts, err := instances(name, node)
		if err != nil {
			return nil, fmt.Errorf("job %s: %w", name, err)
		}
		for _, in := range insts {
			j, err := buildJob(in, node, def, topVars, topRaw, ctx)
			if err != nil {
				return nil, fmt.Errorf("job %s: %w", in.name, err)
			}
			if j == nil {
				continue
			}
			if !slices.Contains(stages, j.Stage) {
				return nil, fmt.Errorf("job %s: stage %q is not declared in stages", in.name, j.Stage)
			}
			byStage[j.Stage] = append(byStage[j.Stage], j)
		}
	}

	var jobs []*Job
	for _, s := range stages {
		jobs = append(jobs, byStage[s]...)
	}
	if len(jobs) == 0 {
		return nil, fmt.Errorf("%w: the rules exclude every job", ErrFiltered)
	}
	cfg.Jobs = jobs
	return cfg, checkNeeds(jobs)
}

func merged(ms ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range ms {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// inherited reads inherit:default or inherit:variables: true, false or a list of names.
func inherited(n *yaml.Node) (func(string) bool, error) {
	if n == nil {
		return func(string) bool { return true }, nil
	}
	if n.Kind == yaml.ScalarNode {
		all, err := strconv.ParseBool(n.Value)
		return func(string) bool { return all }, err
	}
	names, ok := scalars(n)
	if !ok {
		return nil, fmt.Errorf("line %d: inherit takes true, false or a list", n.Line)
	}
	return func(k string) bool { return slices.Contains(names, k) }, nil
}

type ciJob struct {
	Stage         string         `yaml:"stage"`
	Image         any            `yaml:"image"`
	Services      []any          `yaml:"services"`
	BeforeScript  lines          `yaml:"before_script"`
	Script        lines          `yaml:"script"`
	AfterScript   lines          `yaml:"after_script"`
	Tags          []string       `yaml:"tags"`
	AllowFailure  any            `yaml:"allow_failure"`
	Dependencies  *[]string      `yaml:"dependencies"`
	Artifacts     map[string]any `yaml:"artifacts"`
	Cache         any            `yaml:"cache"`
	Timeout       string         `yaml:"timeout"`
	Environment   any            `yaml:"environment"`
	Retry         any            `yaml:"retry"`
	Interruptible bool           `yaml:"interruptible"`
	Release       any            `yaml:"release"`
	ResourceGroup string         `yaml:"resource_group"`
}

// manualConfirmation reads the job's manual_confirmation message. It is kept literal: GitLab does not say it is expanded.
func manualConfirmation(n *yaml.Node) (string, error) {
	v := mapGet(n, "manual_confirmation")
	if v == nil {
		return "", nil
	}
	for v.Kind == yaml.AliasNode {
		v = v.Alias
	}
	if v.Kind != yaml.ScalarNode || v.ShortTag() != "!!str" {
		return "", fmt.Errorf("line %d: manual_confirmation must be a string", v.Line)
	}
	return v.Value, nil
}

// autoCancel reads workflow:auto_cancel (or a workflow rule's) over what ac already holds.
func autoCancel(n *yaml.Node, ac *AutoCancel) error {
	if n == nil {
		return nil
	}
	keys := []string{"on_new_commit", "on_job_failure"}
	if bad := unsupported(n, keys); len(bad) > 0 {
		return supportedErr("auto_cancel", bad, keys)
	}
	if v := mapGet(n, "on_new_commit"); v != nil {
		if !slices.Contains([]string{"conservative", "interruptible", "none"}, v.Value) {
			return fmt.Errorf("auto_cancel: on_new_commit must be conservative, interruptible or none")
		}
		ac.OnNewCommit = v.Value
	}
	if v := mapGet(n, "on_job_failure"); v != nil {
		if v.Value != "none" && v.Value != "all" {
			return fmt.Errorf("auto_cancel: on_job_failure must be none or all")
		}
		ac.OnJobFailure = v.Value
	}
	return nil
}

// instance is one job a definition expands to: itself, or one per parallel index or matrix combination.
type instance struct {
	name, group string
	vars        map[string]string
}

const maxParallel = 200

// instances expands parallel: N into "name 1/N", ... and parallel:matrix into "name: [a, b]", ...
func instances(name string, n *yaml.Node) ([]instance, error) {
	p := mapGet(n, "parallel")
	if p == nil {
		return []instance{{name: name, group: name}}, nil
	}
	var out []instance
	if p.Kind == yaml.ScalarNode {
		total, err := strconv.Atoi(p.Value)
		if err != nil || total < 1 || total > maxParallel {
			return nil, fmt.Errorf("parallel must be a number from 1 to %d", maxParallel)
		}
		for i := 1; i <= total; i++ {
			out = append(out, instance{name: fmt.Sprintf("%s %d/%d", name, i, total), group: name, vars: map[string]string{}})
		}
	} else {
		if bad := unsupported(p, []string{"matrix"}); len(bad) > 0 {
			return nil, supportedErr("parallel", bad, []string{"matrix"})
		}
		combos, err := matrix(mapGet(p, "matrix"))
		if err != nil {
			return nil, err
		}
		for _, c := range combos {
			out = append(out, instance{name: matrixName(name, c), group: name, vars: c.vars})
		}
	}
	if len(out) > maxParallel {
		return nil, fmt.Errorf("parallel makes more than %d jobs", maxParallel)
	}
	for i := range out {
		out[i].vars["CI_NODE_INDEX"] = strconv.Itoa(i + 1)
		out[i].vars["CI_NODE_TOTAL"] = strconv.Itoa(len(out))
	}
	return out, nil
}

type combo struct {
	values []string // in the order the keys are written, for the job name
	vars   map[string]string
}

// matrix lists every combination of a parallel:matrix (or of a needs:parallel:matrix).
func matrix(n *yaml.Node) ([]combo, error) {
	if n == nil || n.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("parallel:matrix must be a list of mappings")
	}
	var out []combo
	for _, entry := range n.Content {
		if entry.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("line %d: each matrix entry must be a mapping", entry.Line)
		}
		combos := []combo{{vars: map[string]string{}}}
		for i := 0; i+1 < len(entry.Content); i += 2 {
			k := entry.Content[i].Value
			vals, ok := scalars(entry.Content[i+1])
			if !ok {
				return nil, fmt.Errorf("line %d: matrix values must be a value or a list", entry.Line)
			}
			var next []combo
			for _, c := range combos {
				for _, v := range vals {
					vars := maps(c.vars)
					vars[k] = v
					next = append(next, combo{values: append(slices.Clone(c.values), v), vars: vars})
				}
			}
			combos = next
		}
		out = append(out, combos...)
	}
	return out, nil
}

func matrixName(name string, c combo) string {
	return name + ": [" + strings.Join(c.values, ", ") + "]"
}

// buildJob applies defaults and rules to one job. A nil job means its rules leave it out.
// literal escapes the values of expand: false variables as $$, so expand puts them in verbatim.
func literal(vars map[string]string, raw map[string]bool) map[string]string {
	out := make(map[string]string, len(vars))
	for k, v := range vars {
		if raw[k] {
			v = strings.ReplaceAll(v, "$", "$$")
		}
		out[k] = v
	}
	return out
}

// topRaw are the top-level variables with expand: false.
func buildJob(in instance, n, def *yaml.Node, topVars map[string]string, topRaw map[string]bool, ctx *Context) (*Job, error) {
	trigger := mapGet(n, "trigger") != nil
	inDef, inVars := func(string) bool { return !trigger }, func(string) bool { return true }
	if in := mapGet(n, "inherit"); in != nil {
		if bad := unsupported(in, []string{"default", "variables"}); len(bad) > 0 {
			return nil, supportedErr("inherit", bad, []string{"default", "variables"})
		}
		var err error
		if inDef, err = inherited(mapGet(in, "default")); err != nil {
			return nil, err
		}
		if inVars, err = inherited(mapGet(in, "variables")); err != nil {
			return nil, err
		}
	}
	for i := 0; i+1 < len(def.Content); i += 2 {
		if k := def.Content[i].Value; !trigger && inDef(k) && mapGet(n, k) == nil {
			n = mapWith(n, k, def.Content[i+1])
		}
	}

	vars, raw := map[string]string{}, map[string]bool{}
	for k, v := range topVars {
		if inVars(k) {
			vars[k], raw[k] = v, topRaw[k]
		}
	}
	own, err := decodeVars(mapGet(n, "variables"))
	if err != nil {
		return nil, err
	}
	ownRaw := rawKeys(mapGet(n, "variables"))
	for k, v := range own {
		vars[k], raw[k] = v, ownRaw[k]
	}
	for k, v := range in.vars {
		vars[k], raw[k] = v, false
	}
	for k, v := range ctx.Variables {
		vars[k], raw[k] = v, false
	}

	when := ""
	if w := mapGet(n, "when"); w != nil {
		when = w.Value
	}
	var allowFailure *bool
	manualByRule := false
	startIn := mapGet(n, "start_in")
	if r := mapGet(n, "rules"); r != nil {
		if mapGet(n, "only") != nil || mapGet(n, "except") != nil {
			return nil, fmt.Errorf("rules cannot be used with only or except")
		}
		ok, rl, err := matchRules(r, merged(ctx.Vars, literal(vars, raw)), ctx, ruleKeys)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, nil
		}
		for k, v := range rl.Variables {
			vars[k], raw[k] = v, false
		}
		if rl.When != "" {
			when, manualByRule = rl.When, rl.When == Manual
			if rl.StartIn != nil {
				startIn = rl.StartIn
			}
		}
		if when != Delayed && rl.StartIn == nil {
			startIn = nil // the job's start_in only applies when a rule leaves the job delayed
		}
		if rl.AllowFailure != nil {
			allowFailure = rl.AllowFailure
		}
	} else if ok, err := onlyExcept(n, merged(ctx.Vars, literal(vars, raw)), ctx); err != nil || !ok {
		return nil, err
	}
	if when == "" {
		when = "on_success"
	}
	if when == "never" {
		return nil, nil
	}
	if !slices.Contains([]string{"on_success", "on_failure", "always", Manual, Delayed}, when) {
		return nil, fmt.Errorf("when: %s is not supported (supported: on_success, on_failure, always, manual, delayed, never)", when)
	}
	startInSec, err := delay(when, startIn)
	if err != nil {
		return nil, err
	}
	// Only jobs that run are checked, so templates can carry jobs for features gciwog lacks.
	keys := jobKeys
	if trigger {
		keys = triggerKeys
	}
	if bad := unsupported(n, keys); len(bad) > 0 {
		return nil, supportedErr("", bad, keys)
	}
	confirm, err := manualConfirmation(n)
	if err != nil {
		return nil, err
	}
	var c ciJob
	if err := n.Decode(&c); err != nil {
		return nil, err
	}
	if c.Stage == "" {
		c.Stage = "test"
	}
	all := merged(ctx.Vars, literal(vars, raw))

	j := &Job{
		Name: in.name, Group: in.group, Stage: c.Stage, When: when, State: Pending, Attempt: 1,
		Script: append(append([]string{}, c.BeforeScript...), c.Script...), After: c.AfterScript,
		Variables: vars, Spec: Spec{Timeout: 3600, StartIn: startInSec},
	}
	for k, r := range raw {
		if r {
			j.Spec.Raw = append(j.Spec.Raw, k)
		}
	}
	slices.Sort(j.Spec.Raw)
	switch af := c.AllowFailure.(type) {
	case nil:
	case bool:
		if allowFailure == nil {
			allowFailure = &af
		}
	case map[string]any:
		if err := onlyKeys(af, "exit_codes"); err != nil {
			return nil, fmt.Errorf("allow_failure: %w", err)
		}
		if j.Spec.AllowExitCodes, err = ints(af["exit_codes"]); err != nil {
			return nil, fmt.Errorf("allow_failure:exit_codes: %w", err)
		}
	default:
		return nil, fmt.Errorf("allow_failure must be true, false or {exit_codes: ...}")
	}
	j.AllowFailure = when == Manual && !manualByRule
	if allowFailure != nil {
		j.AllowFailure = *allowFailure
	}
	if trigger {
		if j.Spec.Trigger, err = triggerSpec(mapGet(n, "trigger"), all); err != nil {
			return nil, fmt.Errorf("trigger: %w", err)
		}
		j.Image = ""
	} else if len(c.Script) == 0 {
		return nil, fmt.Errorf("script is required")
	}
	for _, t := range c.Tags {
		j.Tags = append(j.Tags, expand(t, all))
	}

	if !trigger {
		if j.Spec.Image, err = imageSpec(c.Image, all); err != nil {
			return nil, fmt.Errorf("image: %w", err)
		}
		j.Image, _ = j.Spec.Image["name"].(string)
	}
	for _, s := range c.Services {
		svc, err := imageSpec(s, all)
		if err != nil {
			return nil, fmt.Errorf("services: %w", err)
		}
		j.Spec.Services = append(j.Spec.Services, svc)
	}
	if j.Spec.Cache, err = cacheSpec(c.Cache, all, ctx); err != nil {
		return nil, fmt.Errorf("cache: %w", err)
	}
	if j.Spec.Artifacts, err = artifactsSpec(c.Artifacts); err != nil {
		return nil, fmt.Errorf("artifacts: %w", err)
	}
	j.Spec.Interruptible = c.Interruptible
	if when == Manual { // GitLab ignores the message on any other job
		j.Spec.ManualConfirmation = confirm
	}
	j.Spec.ResourceGroup = c.ResourceGroup
	if c.Timeout != "" {
		if j.Spec.Timeout, err = Seconds(c.Timeout); err != nil {
			return nil, fmt.Errorf("timeout: %w", err)
		}
	}
	if j.Spec.IDTokens, err = idTokensSpec(mapGet(n, "id_tokens")); err != nil {
		return nil, fmt.Errorf("id_tokens: %w", err)
	}
	if c.Retry != nil {
		if j.Spec.Retry, err = retrySpec(c.Retry); err != nil {
			return nil, fmt.Errorf("retry: %w", err)
		}
	}
	if ns := mapGet(n, "needs"); ns != nil {
		if ns.Kind != yaml.SequenceNode {
			return nil, fmt.Errorf("needs must be a list")
		}
		j.Needs = []Need{}
		for _, x := range ns.Content {
			nd, err := need(x, all)
			if err != nil {
				return nil, fmt.Errorf("needs: %w", err)
			}
			if trigger && nd.Remote() {
				return nil, fmt.Errorf("needs: pipeline and project cannot be used in a trigger job")
			}
			j.Needs = append(j.Needs, nd)
		}
		projects, remote := 0, 0
		for _, n := range j.Needs {
			if n.Project != "" {
				projects++
			}
			if n.Remote() {
				remote++
			}
		}
		if remote > maxRemoteNeeds {
			return nil, fmt.Errorf("needs: at most %d entries on other pipelines or projects", maxRemoteNeeds)
		}
		if projects > maxProjectNeeds {
			return nil, fmt.Errorf("needs: at most %d project entries", maxProjectNeeds)
		}
	}
	if c.Dependencies != nil {
		j.Spec.Dependencies = append([]string{}, *c.Dependencies...)
	}
	if err := environment(c.Environment, j, all); err != nil {
		return nil, fmt.Errorf("environment: %w", err)
	}
	if j.Spec.Release, err = release(c.Release, all, ctx); err != nil {
		return nil, fmt.Errorf("release: %w", err)
	}
	return j, nil
}

// onlyExcept applies the older only: and except:. Each key given (refs, variables, changes,
// kubernetes) must have a condition that holds: then only keeps the job and except drops it.
func onlyExcept(n *yaml.Node, vars map[string]string, ctx *Context) (bool, error) {
	o := mapGet(n, "only")
	if o == nil {
		// GitLab's default, which leaves jobs without rules out of merge request pipelines.
		o = &yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{{Kind: yaml.ScalarNode, Value: "branches"}, {Kind: yaml.ScalarNode, Value: "tags"}}}
	}
	if ok, err := refPolicy(o, vars, ctx); err != nil || !ok {
		return false, err
	}
	if e := mapGet(n, "except"); e != nil {
		ok, err := refPolicy(e, vars, ctx)
		return !ok, err
	}
	return true, nil
}

var policyKeys = []string{"refs", "variables", "changes", "kubernetes"}

func refPolicy(n *yaml.Node, vars map[string]string, ctx *Context) (bool, error) {
	if n.Kind != yaml.MappingNode {
		n = &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{{Kind: yaml.ScalarNode, Value: "refs"}, n}}
	}
	if bad := unsupported(n, policyKeys); len(bad) > 0 {
		return false, supportedErr("only/except", bad, policyKeys)
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i].Value, n.Content[i+1]
		match := false
		switch k {
		case "refs":
			refs, ok := scalars(v)
			if !ok {
				return false, fmt.Errorf("only/except refs must be a list")
			}
			for _, ref := range refs {
				match = match || refMatches(ref, vars)
			}
		case "variables":
			exprs, ok := scalars(v)
			if !ok {
				return false, fmt.Errorf("only/except variables must be a list of expressions")
			}
			for _, e := range exprs {
				ok, err := evalIf(e, vars)
				if err != nil {
					return false, err
				}
				match = match || ok
			}
		case "changes":
			var err error
			if match, err = changed(v, vars, ctx); err != nil {
				return false, err
			}
		case "kubernetes":
			match = false // there is no Kubernetes integration, so it is never active
		}
		if !match {
			return false, nil
		}
	}
	return true, nil
}

// refSources maps only/except keywords to the pipeline sources they mean.
var refSources = map[string][]string{
	"pushes": {"push"}, "api": {"api"}, "web": {"web"}, "schedules": {"schedule"}, "triggers": {"trigger"},
	"pipelines": {"pipeline", "parent_pipeline"}, "merge_requests": {"merge_request_event"}, "external": {"external"},
	"external_pull_requests": {"external_pull_request_event"}, "chat": {"chat"},
}

func refMatches(pattern string, vars map[string]string) bool {
	if !strings.HasPrefix(pattern, "/") {
		if name, project, ok := strings.Cut(pattern, "@"); ok {
			if project != vars["CI_PROJECT_PATH"] {
				return false
			}
			pattern = name
		}
	}
	switch pattern {
	case "branches":
		return vars["CI_COMMIT_BRANCH"] != ""
	case "tags":
		return vars["CI_COMMIT_TAG"] != ""
	}
	if sources, ok := refSources[pattern]; ok {
		return slices.Contains(sources, vars["CI_PIPELINE_SOURCE"])
	}
	ref := vars["CI_COMMIT_REF_NAME"]
	if strings.HasPrefix(pattern, "/") {
		toks, err := lex(pattern)
		if err != nil || len(toks) != 1 || toks[0].kind != "re" {
			return false
		}
		re, err := regexp.Compile(toks[0].text)
		return err == nil && re.MatchString(ref)
	}
	return pattern == ref
}

func ints(v any) ([]int, error) {
	switch x := v.(type) {
	case int:
		return []int{x}, nil
	case []any:
		var out []int
		for _, e := range x {
			i, ok := e.(int)
			if !ok {
				return nil, fmt.Errorf("expected numbers")
			}
			out = append(out, i)
		}
		return out, nil
	}
	return nil, fmt.Errorf("expected a number or a list of numbers")
}

// retryWhen are the failure reasons retry:when accepts, as gitlab-runner reports them.
var retryWhen = []string{"always", "unknown_failure", "script_failure", "api_failure", "stuck_or_timeout_failure",
	"runner_system_failure", "runner_unsupported", "stale_schedule", "job_execution_timeout", "archived_failure",
	"unmet_prerequisites", "scheduler_failure", "data_integrity_failure"}

func retrySpec(v any) (*Retry, error) {
	r := &Retry{When: []string{"always"}}
	switch x := v.(type) {
	case int:
		r.Max = x
	case map[string]any:
		if err := onlyKeys(x, "max", "when", "exit_codes"); err != nil {
			return nil, err
		}
		r.Max, _ = x["max"].(int)
		if w, err := strList(x["when"]); err != nil {
			return nil, fmt.Errorf("when: %w", err)
		} else if w != nil {
			r.When = w
		}
		for _, w := range r.When {
			if !slices.Contains(retryWhen, w) {
				return nil, fmt.Errorf("when: %s is not a failure reason (%s)", w, strings.Join(retryWhen, ", "))
			}
		}
		if x["exit_codes"] != nil {
			var err error
			if r.ExitCodes, err = ints(x["exit_codes"]); err != nil {
				return nil, fmt.Errorf("exit_codes: %w", err)
			}
		}
	default:
		return nil, fmt.Errorf("expected a number or {max, when, exit_codes}")
	}
	if r.Max < 0 || r.Max > 2 {
		return nil, fmt.Errorf("max must be 0, 1 or 2")
	}
	return r, nil
}

var forwardKeys = []string{"yaml_variables", "pipeline_variables"}

// triggerSpec reads trigger: a project to run, or the files of a child pipeline.
func triggerSpec(n *yaml.Node, vars map[string]string) (*Trigger, error) {
	t := &Trigger{ForwardYAML: true}
	if n.Kind == yaml.ScalarNode {
		t.Project = expand(n.Value, vars)
		return t, nil
	}
	if n.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("expected a project or a mapping")
	}
	keys := []string{"project", "branch", "strategy", "forward", "include"}
	if bad := unsupported(n, keys); len(bad) > 0 {
		return nil, supportedErr("", bad, keys)
	}
	if p := mapGet(n, "project"); p != nil {
		t.Project = expand(p.Value, vars)
	}
	if b := mapGet(n, "branch"); b != nil {
		t.Branch = expand(b.Value, vars)
	}
	if s := mapGet(n, "strategy"); s != nil {
		if s.Value != "depend" {
			return nil, fmt.Errorf("strategy must be depend")
		}
		t.Strategy = s.Value
	}
	if f := mapGet(n, "forward"); f != nil {
		if bad := unsupported(f, forwardKeys); len(bad) > 0 {
			return nil, supportedErr("forward", bad, forwardKeys)
		}
		if y := mapGet(f, "yaml_variables"); y != nil {
			t.ForwardYAML = y.Value == "true"
		}
		if p := mapGet(f, "pipeline_variables"); p != nil {
			t.ForwardPipeline = p.Value == "true"
		}
	}
	if inc := mapGet(n, "include"); inc != nil {
		if t.Project != "" {
			return nil, fmt.Errorf("use either project or include")
		}
		b, err := yaml.Marshal(&yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{{Kind: yaml.ScalarNode, Value: "include"}, inc}})
		if err != nil {
			return nil, err
		}
		t.Include = string(b)
	}
	if t.Project == "" && t.Include == "" {
		return nil, fmt.Errorf("needs project or include")
	}
	return t, nil
}

func strList(v any) ([]string, error) {
	switch x := v.(type) {
	case nil:
		return nil, nil
	case string:
		return []string{x}, nil
	case []any:
		var out []string
		for _, e := range x {
			s, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("expected a list of strings")
			}
			out = append(out, s)
		}
		return out, nil
	}
	return nil, fmt.Errorf("expected a string or a list of strings")
}

func onlyKeys(m map[string]any, allowed ...string) error {
	for k := range m {
		if !slices.Contains(allowed, k) {
			return fmt.Errorf("%s is not supported (supported: %s)", k, strings.Join(allowed, ", "))
		}
	}
	return nil
}

// imageSpec builds the runner's image or service definition from image: or a services: entry.
func imageSpec(v any, vars map[string]string) (map[string]any, error) {
	switch x := v.(type) {
	case nil:
		return map[string]any{"name": ""}, nil // the runner's default image
	case string:
		return map[string]any{"name": expand(x, vars)}, nil
	case map[string]any:
		if err := onlyKeys(x, "name", "alias", "entrypoint", "command", "pull_policy", "variables", "docker"); err != nil {
			return nil, err
		}
		name, _ := x["name"].(string)
		if name == "" {
			return nil, fmt.Errorf("name is required")
		}
		out := map[string]any{"name": expand(name, vars)}
		if a, ok := x["alias"].(string); ok {
			out["alias"] = a
		}
		for _, k := range []string{"entrypoint", "command", "pull_policy"} {
			l, err := strList(x[k])
			if err != nil {
				return nil, fmt.Errorf("%s: %w", k, err)
			}
			if l != nil {
				out[k] = l
			}
		}
		if vs, ok := x["variables"].(map[string]any); ok {
			var list []map[string]any
			for k, v := range vs {
				list = append(list, map[string]any{"key": k, "value": fmt.Sprint(v)})
			}
			out["variables"] = list
		}
		if d, ok := x["docker"].(map[string]any); ok {
			out["executor_opts"] = map[string]any{"docker": d}
		}
		return out, nil
	}
	return nil, fmt.Errorf("expected a name or a mapping")
}

func cacheSpec(v any, vars map[string]string, ctx *Context) ([]map[string]any, error) {
	var items []any
	switch x := v.(type) {
	case nil:
		return nil, nil
	case []any:
		items = x
	default:
		items = []any{x}
	}
	var out []map[string]any
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("each cache must be a mapping")
		}
		if err := onlyKeys(m, "key", "paths", "untracked", "policy", "when", "fallback_keys", "unprotect"); err != nil {
			return nil, err
		}
		key := "default"
		switch k := m["key"].(type) {
		case nil:
		case string:
			key = k
		case int:
			key = strconv.Itoa(k)
		case map[string]any:
			var err error
			if key, err = filesKey(k, vars, ctx); err != nil {
				return nil, fmt.Errorf("key: %w", err)
			}
		default:
			return nil, fmt.Errorf("key must be a string or {files, prefix}")
		}
		paths, err := strList(m["paths"])
		if err != nil {
			return nil, fmt.Errorf("paths: %w", err)
		}
		fallback, err := strList(m["fallback_keys"])
		if err != nil {
			return nil, fmt.Errorf("fallback_keys: %w", err)
		}
		c := map[string]any{"key": key, "paths": paths, "policy": "pull-push", "when": "on_success", "fallback_keys": fallback}
		c["untracked"], _ = m["untracked"].(bool)
		if p, ok := m["policy"].(string); ok {
			c["policy"] = p
		}
		if w, ok := m["when"].(string); ok {
			c["when"] = w
		}
		out = append(out, c)
	}
	return out, nil
}

// filesKey computes cache:key:files: a hash of the listed files, so the cache changes when they do.
// GitLab hashes the commits that last changed them; hashing the contents changes at the same times.
func filesKey(k map[string]any, vars map[string]string, ctx *Context) (string, error) {
	if err := onlyKeys(k, "files", "prefix"); err != nil {
		return "", err
	}
	files, err := strList(k["files"])
	if err != nil || len(files) == 0 || len(files) > 2 {
		return "", fmt.Errorf("files must list one or two files")
	}
	if ctx.ReadFile == nil {
		return "", fmt.Errorf("key:files is not available here")
	}
	h := sha256.New()
	found := false
	for _, f := range files {
		data, err := ctx.ReadFile(strings.TrimPrefix(expand(f, vars), "/"))
		if err != nil {
			continue // a missing file does not count, as in GitLab
		}
		found = true
		fmt.Fprintf(h, "%s\x00%d\x00", f, len(data))
		h.Write(data)
	}
	key := "default"
	if found {
		key = hex.EncodeToString(h.Sum(nil))[:40]
	}
	if prefix, _ := k["prefix"].(string); prefix != "" {
		key = expand(prefix, vars) + "-" + key
	}
	return key, nil
}

// reportFormats are the upload formats GitLab uses per report type; others are raw.
var reportFormats = map[string]string{
	"junit": "gzip", "dotenv": "gzip", "metrics": "gzip", "cobertura": "gzip", "jacoco": "gzip", "cyclonedx": "gzip", "annotations": "gzip",
}

// artifactsSpec turns artifacts: into the runner's list: one zip archive for paths, one upload per report.
func artifactsSpec(m map[string]any) ([]map[string]any, error) {
	if m == nil {
		return nil, nil
	}
	if err := onlyKeys(m, "paths", "exclude", "name", "untracked", "when", "expire_in", "reports", "expose_as", "public", "access"); err != nil {
		return nil, err
	}
	paths, err := strList(m["paths"])
	if err != nil {
		return nil, fmt.Errorf("paths: %w", err)
	}
	exclude, err := strList(m["exclude"])
	if err != nil {
		return nil, fmt.Errorf("exclude: %w", err)
	}
	untracked, _ := m["untracked"].(bool)
	when, _ := m["when"].(string)
	if when == "" {
		when = "on_success"
	}
	expire, _ := m["expire_in"].(string)
	var out []map[string]any
	if len(paths) > 0 || untracked {
		name, _ := m["name"].(string)
		if name == "" {
			name = "artifacts"
		}
		out = append(out, map[string]any{
			"name": name, "untracked": untracked, "paths": paths, "exclude": exclude, "when": when,
			"artifact_type": "archive", "artifact_format": "zip", "expire_in": expire,
		})
	}
	reports, _ := m["reports"].(map[string]any)
	types := make([]string, 0, len(reports))
	for t := range reports {
		types = append(types, t)
	}
	slices.Sort(types)
	for _, t := range types {
		artifactType := t
		var p []string
		var err error
		if t == "coverage_report" {
			artifactType, p, err = coverageReport(reports[t])
		} else {
			p, err = strList(reports[t])
		}
		if err != nil {
			return nil, fmt.Errorf("reports:%s: %w", t, err)
		}
		if slices.ContainsFunc(out, func(a map[string]any) bool { return a["artifact_type"] == artifactType }) {
			return nil, fmt.Errorf("reports:%s: artifact type %s is already declared by another report", t, artifactType)
		}
		format := reportFormats[artifactType]
		if format == "" {
			format = "raw"
		}
		out = append(out, map[string]any{
			"name": t, "paths": p, "when": "always", "artifact_type": artifactType, "artifact_format": format, "expire_in": expire,
		})
	}
	return out, nil
}

// coverageReport reads the coverage_report map; like GitLab, the runner gets the coverage format as the artifact type.
func coverageReport(v any) (string, []string, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return "", nil, fmt.Errorf("expected a map with coverage_format and path")
	}
	if err := onlyKeys(m, "coverage_format", "path"); err != nil {
		return "", nil, err
	}
	format, _ := m["coverage_format"].(string)
	if format != "cobertura" && format != "jacoco" {
		return "", nil, fmt.Errorf("coverage_format must be cobertura or jacoco")
	}
	paths, err := strList(m["path"])
	if err != nil {
		return "", nil, fmt.Errorf("path: %w", err)
	}
	if len(paths) == 0 {
		return "", nil, fmt.Errorf("path is required")
	}
	if slices.Contains(paths, "") {
		return "", nil, fmt.Errorf("path: entries must not be empty")
	}
	return format, paths, nil
}

func need(x *yaml.Node, vars map[string]string) (Need, error) {
	n := Need{Artifacts: true}
	switch x.Kind {
	case yaml.ScalarNode:
		n.Job = x.Value
		return n, nil
	case yaml.MappingNode:
		keys := []string{"pipeline", "job", "artifacts", "optional", "parallel"}
		if mapGet(x, "project") != nil {
			keys = []string{"project", "job", "ref", "artifacts"}
		}
		if bad := unsupported(x, keys); len(bad) > 0 {
			return Need{}, supportedErr("", bad, keys)
		}
		if mapGet(x, "project") != nil {
			return projectNeed(x, vars)
		}
		if j := mapGet(x, "job"); j != nil {
			n.Job = j.Value
		}
		if a := mapGet(x, "artifacts"); a != nil {
			n.Artifacts = a.Value == "true"
		}
		if o := mapGet(x, "optional"); o != nil {
			n.Optional = o.Value == "true"
		}
		if p := mapGet(x, "parallel"); p != nil {
			combos, err := matrix(mapGet(p, "matrix")) // read from nodes: the key order makes the job names
			if err != nil {
				return Need{}, err
			}
			for _, c := range combos {
				n.instances = append(n.instances, c.values)
			}
		}
		if n.Job == "" {
			return Need{}, fmt.Errorf("job is required")
		}
		if p := mapGet(x, "pipeline"); p != nil {
			if n.instances != nil {
				return Need{}, fmt.Errorf("pipeline cannot be used with parallel")
			}
			id, err := strconv.ParseInt(expand(p.Value, vars), 10, 64)
			if err != nil || id <= 0 {
				return Need{}, fmt.Errorf("pipeline %q is not a pipeline ID", expand(p.Value, vars))
			}
			if id == pipelineID(vars) {
				return Need{}, fmt.Errorf("pipeline cannot be the current pipeline; use needs:job")
			}
			n.Pipeline = id
		}
		return n, nil
	}
	return Need{}, fmt.Errorf("each entry must be a job name or {job: ...}")
}

// projectNeed reads needs:project, where project, job, ref and artifacts: true are all required.
func projectNeed(x *yaml.Node, vars map[string]string) (Need, error) {
	n := Need{Artifacts: true}
	for _, f := range []struct {
		key string
		dst *string
	}{{"project", &n.Project}, {"job", &n.Job}, {"ref", &n.Ref}} {
		v := mapGet(x, f.key)
		if v == nil || expand(v.Value, vars) == "" {
			return Need{}, fmt.Errorf("project needs %s", f.key)
		}
		*f.dst = expand(v.Value, vars)
	}
	var artifacts bool
	if a := mapGet(x, "artifacts"); a == nil || a.Decode(&artifacts) != nil || !artifacts {
		return Need{}, fmt.Errorf("artifacts must be true")
	}
	return n, nil
}

const (
	maxProjectNeeds = 5
	maxRemoteNeeds  = 50 // GitLab's limit of jobs in needs
)

var slugChars = regexp.MustCompile(`[^a-z0-9]+`)

// environment adds the CI_ENVIRONMENT_* variables. Deployments are not tracked.
func environment(v any, j *Job, vars map[string]string) error {
	var name, url, action, tier string
	switch x := v.(type) {
	case nil:
		return nil
	case string:
		name = x
	case map[string]any:
		if err := onlyKeys(x, "name", "url", "action", "on_stop", "auto_stop_in", "deployment_tier", "kubernetes"); err != nil {
			return err
		}
		name, _ = x["name"].(string)
		url, _ = x["url"].(string)
		action, _ = x["action"].(string)
		tier, _ = x["deployment_tier"].(string)
	default:
		return fmt.Errorf("expected a name or a mapping")
	}
	name = expand(name, vars)
	slug := strings.Trim(slugChars.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(slug) > 24 {
		slug = slug[:24]
	}
	if action == "" {
		action = "start"
	}
	j.Spec.Environment = name
	for k, val := range map[string]string{
		"CI_ENVIRONMENT_NAME": name, "CI_ENVIRONMENT_SLUG": slug, "CI_ENVIRONMENT_URL": url,
		"CI_ENVIRONMENT_ACTION": action, "CI_ENVIRONMENT_TIER": tier,
	} {
		if val != "" {
			j.Variables[k] = val
		}
	}
	return nil
}

var durationPart = regexp.MustCompile(`(\d+)\s*([a-z]*)`)

// Seconds parses GitLab durations such as "3h", "1h 30m", "90 minutes" or "3600".
func Seconds(s string) (int, error) {
	units := map[string]int{"": 1, "s": 1, "sec": 1, "secs": 1, "second": 1, "seconds": 1,
		"m": 60, "min": 60, "mins": 60, "minute": 60, "minutes": 60,
		"h": 3600, "hr": 3600, "hrs": 3600, "hour": 3600, "hours": 3600,
		"d": 86400, "day": 86400, "days": 86400, "w": 604800, "week": 604800, "weeks": 604800}
	total := 0
	rest := strings.ToLower(s)
	for _, m := range durationPart.FindAllStringSubmatch(rest, -1) {
		u, ok := units[m[2]]
		if !ok {
			return 0, fmt.Errorf("unknown unit in %q", s)
		}
		n, _ := strconv.Atoi(m[1])
		total += n * u
		rest = strings.Replace(rest, m[0], "", 1)
	}
	if total == 0 || strings.Trim(rest, " ,and") != "" {
		return 0, fmt.Errorf("cannot read %q", s)
	}
	return total, nil
}

// checkNeeds expands needs and dependencies on parallel jobs to their instances, drops optional
// needs on jobs the rules left out, and rejects unknown jobs and cycles.
func checkNeeds(jobs []*Job) error {
	byName := map[string]*Job{}
	groups := map[string][]string{}
	for _, j := range jobs {
		byName[j.Name] = j
		groups[j.Group] = append(groups[j.Group], j.Name)
	}
	resolve := func(name string, instances [][]string) []string {
		if instances != nil {
			var out []string
			for _, vals := range instances {
				out = append(out, matrixName(name, combo{values: vals}))
			}
			return out
		}
		if byName[name] != nil {
			return []string{name}
		}
		return groups[name]
	}
	for _, j := range jobs {
		if j.Needs != nil {
			kept := []Need{}
			for _, n := range j.Needs {
				if n.Remote() {
					kept = append(kept, n) // another pipeline or project: the coordinator resolves it
					continue
				}
				names := resolve(n.Job, n.instances)
				found := len(names) > 0
				for _, name := range names {
					found = found && byName[name] != nil
				}
				if !found {
					if n.Optional {
						continue
					}
					return fmt.Errorf("job %s: needs %s, which is not in the pipeline", j.Name, n.Job)
				}
				for _, name := range names {
					kept = append(kept, Need{Job: name, Artifacts: n.Artifacts})
				}
			}
			j.Needs = kept
		}
		if j.Spec.Dependencies != nil {
			deps := []string{}
			for _, d := range j.Spec.Dependencies {
				names := resolve(d, nil)
				if len(names) == 0 {
					return fmt.Errorf("job %s: dependencies: %s is not in the pipeline", j.Name, d)
				}
				deps = append(deps, names...)
			}
			j.Spec.Dependencies = deps
		}
	}
	state := map[string]int{} // 1 visiting, 2 done
	var visit func(j *Job) error
	visit = func(j *Job) error {
		switch state[j.Name] {
		case 1:
			return fmt.Errorf("job %s: needs form a cycle", j.Name)
		case 2:
			return nil
		}
		state[j.Name] = 1
		for _, n := range j.Needs {
			if n.Remote() {
				continue
			}
			if err := visit(byName[n.Job]); err != nil {
				return err
			}
		}
		state[j.Name] = 2
		return nil
	}
	for _, j := range jobs {
		if err := visit(j); err != nil {
			return err
		}
	}
	return nil
}

// idTokensSpec reads id_tokens: {NAME: {aud: string or list}}, the audiences of the OIDC token each
// variable gets.
func idTokensSpec(n *yaml.Node) (map[string][]string, error) {
	if n == nil {
		return nil, nil
	}
	if n.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("must be a mapping of variable names")
	}
	out := map[string][]string{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		name, t := n.Content[i].Value, n.Content[i+1]
		if !validVarName(name) {
			return nil, fmt.Errorf("%q is not a valid variable name", name)
		}
		if t.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("%s must be a mapping with aud", name)
		}
		if bad := unsupported(t, []string{"aud"}); len(bad) > 0 {
			return nil, supportedErr(name, bad, []string{"aud"})
		}
		var aud []string
		switch a := mapGet(t, "aud"); {
		case a == nil:
		case a.Kind == yaml.ScalarNode:
			aud = []string{a.Value}
		default:
			if err := a.Decode(&aud); err != nil {
				return nil, fmt.Errorf("%s: aud must be a string or a list of strings", name)
			}
		}
		if len(aud) == 0 || slices.Contains(aud, "") {
			return nil, fmt.Errorf("%s: aud is required", name)
		}
		out[name] = aud
	}
	return out, nil
}

var varName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func validVarName(s string) bool { return varName.MatchString(s) }

// pipelineID is the CI_PIPELINE_ID in vars, 0 while the pipeline has none yet.
func pipelineID(vars map[string]string) int64 {
	id, _ := strconv.ParseInt(vars["CI_PIPELINE_ID"], 10, 64)
	return id
}
