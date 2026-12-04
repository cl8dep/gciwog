package pipeline

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestIncludeExtendsReferenceRules(t *testing.T) {
	files := map[string]string{
		"ci/base.yml": `
.base-build:
  extends: .setup
  stage: build
  script: [go build]
  cache: {key: go, paths: [.cache]}
`,
		"ci/never.yml": "never: {script: [x]}\n",
	}
	ctx := &Context{
		Vars: map[string]string{"CI_COMMIT_BRANCH": "main", "CI_DEFAULT_BRANCH": "main", "CI_COMMIT_REF_NAME": "main",
			"CI_PIPELINE_SOURCE": "push", "CI_TEMPLATE_REGISTRY_HOST": "registry.gitlab.com"},
		ReadFile:  func(p string) ([]byte, error) { return []byte(files[p]), nil },
		ListFiles: func() ([]string, error) { return []string{"main.go", "ci/base.yml"}, nil },
	}
	jobs, err := Parse([]byte(`
include:
  - local: /ci/base.yml
  - template: Jobs/Secret-Detection.gitlab-ci.yml
  - local: ci/never.yml
    rules: [{if: $CI_COMMIT_BRANCH == "nope"}]
variables: {DEPLOY: "yes"}
stages: [build, test, deploy]
default:
  image: golang:1.24
  tags: [docker]
.setup:
  before_script: [echo setup]
  variables: {A: "1", B: "1"}
build:
  extends: .base-build
  variables: {B: "2"}
  artifacts: {paths: [bin/], reports: {junit: report.xml}}
test:
  stage: test
  needs: [build]
  script:
    - !reference [.setup, before_script]
    - go test
  rules:
    - if: $CI_COMMIT_BRANCH =~ /^ma/ && $DEPLOY == "yes"
      allow_failure: true
      variables: {RULE: x}
docs:
  stage: test
  script: [echo docs]
  rules: [{exists: ["docs/**/*.md"]}]
deploy:
  stage: deploy
  inherit: {default: [image]}
  script: [echo deploy]
  rules: [{if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH, when: manual}]
  environment: {name: prod/$CI_COMMIT_REF_NAME, url: https://x}
  timeout: 1h 30m
cleanup:
  stage: .post
  when: always
  script: [echo bye]
`), ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	by := map[string]*Job{}
	for _, j := range jobs {
		names = append(names, j.Name)
		by[j.Name] = j
	}
	if got := strings.Join(names, ","); got != "build,secret_detection,test,deploy,cleanup" {
		t.Fatalf("jobs: %s", got)
	}
	b := by["build"]
	if strings.Join(b.Script, "|") != "echo setup|go build" || b.Variables["A"] != "1" || b.Variables["B"] != "2" || b.Variables["DEPLOY"] != "yes" {
		t.Errorf("build extends: %v %v", b.Script, b.Variables)
	}
	if b.Image != "golang:1.24" || !slices.Equal(b.Tags, []string{"docker"}) || b.Spec.Cache[0]["key"] != "go" {
		t.Errorf("build defaults: %s %v %v", b.Image, b.Tags, b.Spec.Cache)
	}
	if a := b.Spec.Artifacts; len(a) != 2 || a[0]["artifact_type"] != "archive" || a[1]["artifact_type"] != "junit" || a[1]["artifact_format"] != "gzip" {
		t.Errorf("build artifacts: %v", a)
	}
	ts := by["test"]
	if !ts.AllowFailure || ts.Variables["RULE"] != "x" || len(ts.Needs) != 1 || ts.Needs[0].Job != "build" || !ts.Needs[0].Artifacts ||
		strings.Join(ts.Script, "|") != "echo setup|go test" {
		t.Errorf("test: %+v", ts)
	}
	sd := by["secret_detection"]
	if sd.Image != "registry.gitlab.com/security-products/secrets:7" || !sd.AllowFailure || !slices.Equal(sd.Tags, []string{"docker"}) {
		t.Errorf("secret_detection: %s %v %v", sd.Image, sd.AllowFailure, sd.Tags)
	}
	d := by["deploy"]
	if d.When != Manual || d.AllowFailure || d.Variables["CI_ENVIRONMENT_NAME"] != "prod/main" || d.Variables["CI_ENVIRONMENT_SLUG"] != "prod-main" ||
		d.Spec.Timeout != 5400 || d.Tags != nil {
		t.Errorf("deploy: %+v", d)
	}
	if c := by["cleanup"]; c.Stage != ".post" || c.When != "always" {
		t.Errorf("cleanup: %+v", c)
	}
}

func TestWorkflowRules(t *testing.T) {
	cfg := []byte("workflow:\n  rules:\n    - if: $CI_COMMIT_BRANCH == 'main'\n      variables: {ENV: prod}\nbuild: {script: [x]}\n")
	jobs, err := Parse(cfg, &Context{Vars: map[string]string{"CI_COMMIT_BRANCH": "main"}})
	if err != nil || jobs[0].Variables["ENV"] != "prod" {
		t.Fatalf("main: %v %+v", err, jobs)
	}
	if _, err := Parse(cfg, &Context{Vars: map[string]string{"CI_COMMIT_BRANCH": "dev"}}); !errors.Is(err, ErrFiltered) {
		t.Fatalf("dev: %v", err)
	}
}

func TestExpressions(t *testing.T) {
	vars := map[string]string{"BR": "main", "EMPTY": "", "LIST": "a, sast b", "RE": "/^ma/", "NESTED": "$BR-x"}
	for expr, want := range map[string]bool{
		`$BR`: true, `$EMPTY`: false, `$NOPE`: false, `$NOPE == null`: true, `$EMPTY == null`: false, `$EMPTY == ""`: true,
		`$BR == "main"`: true, `$BR != 'main'`: false, `$BR =~ /^MA/i`: true, `$BR !~ /^dev/`: true, `$NOPE =~ /x/`: false,
		`$BR =~ $RE`: true, `$LIST =~ /(^|[,[:space:]])sast([,[:space:]]|$)/`: true, `$NESTED == "main-x"`: true,
		`$BR == "dev" || $BR == "main" && $EMPTY`: false, `($BR == "dev" || $BR == "main") && $BR`: true,
		`$BR == "a/b"`: false, `$URL =~ /^https:\/\//`: false,
	} {
		got, err := evalIf(expr, vars)
		if err != nil || got != want {
			t.Errorf("%s = %v, %v; want %v", expr, got, err, want)
		}
	}
	if _, err := evalIf(`$BR ==`, vars); err == nil {
		t.Error("incomplete expression should fail")
	}
}

func TestGlobs(t *testing.T) {
	for glob, cases := range map[string]map[string]bool{
		"**/*.{py,go}": {"main.go": true, "a/b/c.py": true, "a/b.js": false},
		"*.md":         {"README.md": true, "docs/a.md": false},
		"docs/**/*.md": {"docs/a.md": true, "docs/x/y.md": true, "a.md": false},
		"Dockerfile*":  {"Dockerfile": true, "Dockerfile.dev": true, "x/Dockerfile": false},
	} {
		re, err := globRe(glob)
		if err != nil {
			t.Fatal(err)
		}
		for path, want := range cases {
			if re.MatchString(path) != want {
				t.Errorf("%s ~ %s: want %v", glob, path, want)
			}
		}
	}
}

func TestSeconds(t *testing.T) {
	for in, want := range map[string]int{"3h": 10800, "1h 30m": 5400, "90 minutes": 5400, "3600": 3600, "1 day": 86400} {
		if got, err := Seconds(in); err != nil || got != want {
			t.Errorf("%s: %d %v", in, got, err)
		}
	}
	if _, err := Seconds("soon"); err == nil {
		t.Error("soon should fail")
	}
}

// Cases from GitLab CE spec/lib/gitlab/ci/pipeline/expression/statement_spec.rb, as truthiness.
func TestExpressionsGitLabSpec(t *testing.T) {
	vars := map[string]string{"PRESENT_VARIABLE": "my variable", "PATH_VARIABLE": "a/path/variable/value",
		"FULL_PATH_VARIABLE": "/a/full/path/variable/value", "EMPTY_VARIABLE": "",
		"teststring": "abcde", "pattern1": "/^ab.*/", "pattern2": "/^at.*/"}
	for expr, want := range map[string]bool{
		`$PRESENT_VARIABLE == "my variable"`: true, `$PRESENT_VARIABLE == null`: false, `$EMPTY_VARIABLE == null`: false,
		`$EMPTY_VARIABLE`: false, `$UNDEFINED_VARIABLE == null`: true, `$PRESENT_VARIABLE`: true, `$UNDEFINED_VARIABLE`: false,
		`$PRESENT_VARIABLE =~ /var.*e$/`: true, `$PRESENT_VARIABLE =~ /va\r.*e$/`: false, `$PRESENT_VARIABLE =~ /va\/r.*e$/`: false,
		`$PRESENT_VARIABLE =~ /^var.*/`: false, `$EMPTY_VARIABLE =~ /var.*/`: false, `$UNDEFINED_VARIABLE =~ /var.*/`: false,
		`$PRESENT_VARIABLE =~ /VAR.*/i`: true, `$PRESENT_VARIABLE =~ /m/`: true, `$PRESENT_VARIABLE =~ /x/`: false,
		`$PRESENT_VARIABLE =~ /M/i`: true, `$PATH_VARIABLE =~ /path\/variable/`: true,
		`$FULL_PATH_VARIABLE =~ /^\/a\/full\/path\/variable\/value$/`: true, `$FULL_PATH_VARIABLE =~ /\/path\/variable\/value$/`: true,
		`$PRESENT_VARIABLE != "my variable"`: false, `$PRESENT_VARIABLE != null`: true, `$EMPTY_VARIABLE != null`: true,
		`$UNDEFINED_VARIABLE != null`: false, `$PRESENT_VARIABLE !~ /var.*e$/`: false, `$PRESENT_VARIABLE !~ /^var.*/`: true,
		`$PRESENT_VARIABLE !~ /^v\ar.*/`: true, `$PRESENT_VARIABLE !~ /^v\/ar.*/`: true, `$EMPTY_VARIABLE !~ /var.*/`: true,
		`$UNDEFINED_VARIABLE !~ /var.*/`: true, `$PRESENT_VARIABLE !~ /VAR.*/i`: false,
		`$PRESENT_VARIABLE && "string"`: true, `$PRESENT_VARIABLE && $EMPTY_VARIABLE`: false, `$PRESENT_VARIABLE && null`: false,
		`$EMPTY_VARIABLE && $PRESENT_VARIABLE`: false, `$PRESENT_VARIABLE =~ /my var/ && $EMPTY_VARIABLE =~ /nope/`: false,
		`$EMPTY_VARIABLE == "" && $PRESENT_VARIABLE`: true, `$EMPTY_VARIABLE == "" && $PRESENT_VARIABLE != "nope"`: true,
		`$PRESENT_VARIABLE && $UNDEFINED_VARIABLE`: false, `$UNDEFINED_VARIABLE && $PRESENT_VARIABLE`: false,
		`$FULL_PATH_VARIABLE =~ /^\/a\/full\/path\/variable\/value$/ && $PATH_VARIABLE =~ /path\/variable/`:     true,
		`$FULL_PATH_VARIABLE =~ /^\/a\/bad\/path\/variable\/value$/ && $PATH_VARIABLE =~ /path\/variable/`:      false,
		`$FULL_PATH_VARIABLE =~ /^\/a\/bad\/path\/variable\/value$/ || $PATH_VARIABLE =~ /path\/variable/`:      true,
		`$FULL_PATH_VARIABLE =~ /^\/a\/bad\/path\/variable\/value$/ || $PATH_VARIABLE =~ /bad\/path\/variable/`: false,
		`$EMPTY_VARIABLE == "" || $PRESENT_VARIABLE`:                                                            true, `$PRESENT_VARIABLE && null || $EMPTY_VARIABLE == ""`: true,
		`$PRESENT_VARIABLE || $UNDEFINED_VARIABLE`: true, `$UNDEFINED_VARIABLE || $PRESENT_VARIABLE`: true,
		`""`: false, `!""`: true, `"false"`: true, `!"false"`: false, `null`: false, `!null`: true, `"0"`: true, `!"0"`: false,
		`$teststring =~ "abcde"`: true, `$teststring =~ $teststring`: true, `$teststring =~ $pattern1`: true, `$teststring =~ $pattern2`: false,
	} {
		got, err := evalIf(expr, vars)
		if err != nil || got != want {
			t.Errorf("%s = %v, %v; want %v", expr, got, err, want)
		}
	}
}

func names(jobs []*Job) string {
	var out []string
	for _, j := range jobs {
		out = append(out, j.Name)
	}
	return strings.Join(out, ",")
}

func TestOnlyExceptChangesAndParallel(t *testing.T) {
	ctx := &Context{
		Vars: map[string]string{"CI_COMMIT_BRANCH": "feature/x", "CI_COMMIT_REF_NAME": "feature/x", "CI_PIPELINE_SOURCE": "push",
			"CI_PROJECT_PATH": "acme/app"},
		Changes: func(compareTo string) ([]string, bool, error) {
			if compareTo == "main" {
				return []string{"docs/a.md", "src/main.go"}, false, nil
			}
			return []string{"src/main.go"}, false, nil
		},
	}
	jobs, err := Parse([]byte(`
only-branches: {script: [x], only: [branches]}
only-tags: {script: [x], only: [tags]}
only-regex: {script: [x], only: [/^feature\//]}
only-main: {script: [x], only: [main]}
except-feature: {script: [x], except: ["/^feature/"]}
only-vars: {script: [x], only: {refs: [branches], variables: [$CI_PROJECT_PATH == "acme/app"]}}
only-kube: {script: [x], only: {kubernetes: active}}
go-changed: {script: [x], rules: [{changes: ["**/*.go"]}]}
docs-changed: {script: [x], rules: [{changes: ["docs/**"]}]}
docs-vs-main: {script: [x], rules: [{changes: {paths: ["docs/**"], compare_to: main}}]}
shard: {script: [x], parallel: 3}
build:
  script: [x]
  parallel:
    matrix:
      - {OS: [linux, mac], ARCH: amd64}
      - {OS: windows, ARCH: [arm64]}
test-mac:
  script: [x]
  needs: [{job: build, parallel: {matrix: [{OS: mac, ARCH: amd64}]}}]
test-all: {script: [x], needs: [build, shard], dependencies: [build]}
`), ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := "only-branches,only-regex,only-vars,go-changed,docs-vs-main,shard 1/3,shard 2/3,shard 3/3," +
		"build: [linux, amd64],build: [mac, amd64],build: [windows, arm64],test-mac,test-all"
	if got := names(jobs); got != want {
		t.Fatalf("jobs:\n got %s\nwant %s", got, want)
	}
	by := map[string]*Job{}
	for _, j := range jobs {
		by[j.Name] = j
	}
	if v := by["shard 2/3"].Variables; v["CI_NODE_INDEX"] != "2" || v["CI_NODE_TOTAL"] != "3" {
		t.Errorf("shard vars: %v", v)
	}
	if v := by["build: [windows, arm64]"].Variables; v["OS"] != "windows" || v["ARCH"] != "arm64" || v["CI_NODE_TOTAL"] != "3" {
		t.Errorf("matrix vars: %v", v)
	}
	if n := by["test-mac"].Needs; len(n) != 1 || n[0].Job != "build: [mac, amd64]" {
		t.Errorf("needs matrix: %+v", n)
	}
	if n := by["test-all"].Needs; len(n) != 6 || by["test-all"].Spec.Dependencies[2] != "build: [windows, arm64]" {
		t.Errorf("needs on parallel jobs: %+v %v", n, by["test-all"].Spec.Dependencies)
	}
}

func TestRetryTriggerCacheFilesAndExitCodes(t *testing.T) {
	ctx := &Context{
		Vars:     map[string]string{"CI_COMMIT_BRANCH": "main", "CI_COMMIT_REF_NAME": "main"},
		ReadFile: func(p string) ([]byte, error) { return []byte("lock " + p), nil },
	}
	jobs, err := Parse([]byte(`
default: {image: golang}
variables: {ENV: prod}
flaky:
  script: [x]
  retry: {max: 2, when: [script_failure], exit_codes: [137]}
  allow_failure: {exit_codes: [3]}
  cache: {key: {files: [go.sum], prefix: go}, paths: [.go]}
child:
  trigger:
    include: [{local: ci/child.yml}]
    strategy: depend
  variables: {CHILD: "1"}
deploy:
  trigger: {project: acme/deployer, branch: $ENV}
`), ctx)
	if err != nil {
		t.Fatal(err)
	}
	f, c, d := jobs[0], jobs[1], jobs[2]
	if r := f.Spec.Retry; r == nil || r.Max != 2 || r.When[0] != "script_failure" || r.ExitCodes[0] != 137 {
		t.Errorf("retry: %+v", r)
	}
	if f.Spec.AllowExitCodes[0] != 3 || f.AllowFailure {
		t.Errorf("allow_failure exit codes: %v %v", f.Spec.AllowExitCodes, f.AllowFailure)
	}
	if k, _ := f.Spec.Cache[0]["key"].(string); !strings.HasPrefix(k, "go-") || len(k) != 43 {
		t.Errorf("cache key: %q", k)
	}
	if tr := c.Spec.Trigger; tr == nil || tr.Strategy != "depend" || !strings.Contains(tr.Include, "ci/child.yml") || c.Image != "" || c.Variables["CHILD"] != "1" {
		t.Errorf("child trigger: %+v %s", tr, c.Image)
	}
	if tr := d.Spec.Trigger; tr == nil || tr.Project != "acme/deployer" || tr.Branch != "prod" {
		t.Errorf("project trigger: %+v", tr)
	}
	f.State, f.ExitCode = Failed, 3
	if !f.Warning() {
		t.Error("exit code 3 is allowed to fail")
	}
}

func TestSpecInputsAndIncludeProject(t *testing.T) {
	files := map[string]string{
		"acme/templates@v1:/deploy.yml": `spec:
  inputs:
    env: {options: [staging, production]}
    replicas: {type: number, default: 2}
    tags: {type: array, default: [docker]}
    sha: {default: abcdef1234567890}
---
include: [{local: /common.yml}]
"deploy-$[[ inputs.env ]]":
  extends: .common
  tags: $[[ inputs.tags ]]
  variables:
    REPLICAS: $[[ inputs.replicas ]]
    SHORT: $[[ inputs.sha | truncate(0,7) ]]
    QUOTED: $[[ inputs.env | posix_escape ]]
`,
		"acme/templates@v1:/common.yml": ".common: {script: [deploy]}\n",
	}
	ctx := &Context{Vars: map[string]string{"CI_COMMIT_BRANCH": "main"}, ReadProject: func(project, ref, path string) ([]byte, error) {
		data, ok := files[project+"@"+ref+":/"+path]
		if !ok {
			return nil, errors.New("not found " + project + "@" + ref + ":/" + path)
		}
		return []byte(data), nil
	}}
	cfg := `include:
  - project: acme/templates
    ref: v1
    file: /deploy.yml
    inputs: {env: production}
`
	jobs, err := Parse([]byte(cfg), ctx)
	if err != nil {
		t.Fatal(err)
	}
	j := jobs[0]
	if j.Name != "deploy-production" || !slices.Equal(j.Tags, []string{"docker"}) || j.Variables["REPLICAS"] != "2" ||
		j.Variables["SHORT"] != "abcdef1" || j.Variables["QUOTED"] != "production" || j.Script[0] != "deploy" {
		t.Fatalf("job: %s %v %v %v", j.Name, j.Tags, j.Variables, j.Script)
	}
	for in, want := range map[string]string{
		"{env: dev}":               `"dev" is not one of staging, production`,
		"{env: staging, nope: 1}":  "unknown input nope",
		"{replicas: two}":          "input env is required",
		"{env: staging, tags: no}": `input tags: "no" is not a array`,
	} {
		_, err := Parse([]byte(strings.Replace(cfg, "{env: production}", in, 1)), ctx)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", in, err, want)
		}
	}
}

// GitLab's merge request pipelines: jobs without rules or only are branch and tag jobs.
func TestMergeRequestPipelines(t *testing.T) {
	cfg := []byte(`
plain: {script: [x]}
mr-rule:
  script: [x]
  rules: [{if: '$CI_PIPELINE_SOURCE == "merge_request_event"'}]
mr-only:
  script: [x]
  only: [merge_requests]
branch-only:
  script: [x]
  rules: [{if: $CI_COMMIT_BRANCH}]
`)
	names := func(vars map[string]string) (out []string) {
		jobs, err := Parse(cfg, &Context{Vars: vars})
		if err != nil {
			t.Fatal(err)
		}
		for _, j := range jobs {
			out = append(out, j.Name)
		}
		return out
	}
	mr := map[string]string{"CI_PIPELINE_SOURCE": "merge_request_event", "CI_COMMIT_REF_NAME": "feature", "CI_MERGE_REQUEST_IID": "3"}
	if got := strings.Join(names(mr), ","); got != "mr-rule,mr-only" {
		t.Errorf("merge request pipeline: %s", got)
	}
	push := map[string]string{"CI_PIPELINE_SOURCE": "push", "CI_COMMIT_REF_NAME": "feature", "CI_COMMIT_BRANCH": "feature"}
	if got := strings.Join(names(push), ","); got != "plain,branch-only" {
		t.Errorf("branch pipeline: %s", got)
	}

	// The usual workflow that avoids running both for a branch with an open merge request.
	wf := []byte(`
workflow:
  rules:
    - if: $CI_PIPELINE_SOURCE == "merge_request_event"
    - if: $CI_COMMIT_BRANCH && $CI_OPEN_MERGE_REQUESTS
      when: never
    - if: $CI_COMMIT_BRANCH
test:
  script: [x]
  rules: [{when: always}]
`)
	push["CI_OPEN_MERGE_REQUESTS"] = "acme/app!3"
	if _, err := Parse(wf, &Context{Vars: push}); !errors.Is(err, ErrFiltered) {
		t.Fatalf("a branch with an open merge request runs: %v", err)
	}
	if _, err := Parse(wf, &Context{Vars: mr}); err != nil {
		t.Fatal(err)
	}
}

func TestWorkflowNameAndAutoCancel(t *testing.T) {
	cfg := []byte(`
workflow:
  name: 'Deploy $CI_COMMIT_BRANCH ($KIND)'
  auto_cancel:
    on_new_commit: interruptible
  rules:
    - if: $CI_COMMIT_BRANCH == "main"
      variables: {KIND: release}
      auto_cancel: {on_new_commit: none, on_job_failure: all}
    - when: always
      variables: {KIND: preview}
default:
  interruptible: true
build: {script: [x]}
deploy: {script: [x], interruptible: false}
`)
	c, err := ParseConfig(cfg, &Context{Vars: map[string]string{"CI_COMMIT_BRANCH": "main"}})
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "Deploy main (release)" || c.AutoCancel != (AutoCancel{OnNewCommit: "none", OnJobFailure: "all"}) {
		t.Fatalf("main: %q %+v", c.Name, c.AutoCancel)
	}
	if !c.Jobs[0].Spec.Interruptible || c.Jobs[1].Spec.Interruptible {
		t.Fatalf("interruptible: %v %v", c.Jobs[0].Spec.Interruptible, c.Jobs[1].Spec.Interruptible)
	}
	c, err = ParseConfig(cfg, &Context{Vars: map[string]string{"CI_COMMIT_BRANCH": "dev"}})
	if err != nil || c.Name != "Deploy dev (preview)" || c.AutoCancel != (AutoCancel{OnNewCommit: "interruptible"}) {
		t.Fatalf("dev: %q %+v %v", c.Name, c.AutoCancel, err)
	}
	if _, err := ParseConfig([]byte("build: {script: [x], rules: [{auto_cancel: {}}]}\n"), nil); err == nil {
		t.Fatal("auto_cancel is only for workflow rules")
	}
}
