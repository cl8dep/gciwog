package pipeline

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	jobs, err := Parse([]byte(`
stages: [build, test]
image: node:22
before_script: [echo global]
.hidden: {script: [x]}
test:
  stage: test
  script: [echo t]
build:
  stage: build
  image: {name: alpine}
  before_script: [echo own]
  script: [echo b]
`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 || jobs[0].Name != "build" || jobs[1].Name != "test" {
		t.Fatalf("wrong order: %+v", jobs)
	}
	if jobs[0].Image != "alpine" || jobs[1].Image != "node:22" {
		t.Fatalf("wrong images: %s %s", jobs[0].Image, jobs[1].Image)
	}
	if got := jobs[0].Script; len(got) != 2 || got[0] != "echo own" {
		t.Fatalf("job before_script should override global: %v", got)
	}
	if got := jobs[1].Script; len(got) != 2 || got[0] != "echo global" {
		t.Fatalf("global before_script missing: %v", got)
	}

	if _, err := Parse([]byte("x:\n  stage: nope\n  script: [a]\n"), nil); err == nil {
		t.Fatal("undeclared stage should fail")
	}
}

func TestParseTemplatesAndScripts(t *testing.T) {
	jobs, err := Parse([]byte(`
.base: &base
  image: python:3.12
  before_script: [pip install -q x]
.lint: &lint
  - ruff check
  - mypy .
check:
  <<: *base
  script:
    - *lint
    - echo done
one-liner:
  tags: [docker, linux]
  script: echo hi
`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if jobs[0].Image != "python:3.12" || strings.Join(jobs[0].Script, "|") != "pip install -q x|ruff check|mypy .|echo done" {
		t.Fatalf("template job: %+v", jobs[0])
	}
	if strings.Join(jobs[1].Script, "|") != "echo hi" || strings.Join(jobs[1].Tags, ",") != "docker,linux" {
		t.Fatalf("string script: %v", jobs[1].Script)
	}
}

func TestParseRejectsUnsupportedKeywords(t *testing.T) {
	for in, want := range map[string]string{
		".t: &t {release: {}}\nbuild:\n  <<: *t\n  script: [x]\n":                   "release: tag_name is required",
		"build:\n  script: [x]\n  release: {tag_name: v1, milestones: [m]}\n":       "release: milestones is not supported",
		"workflow:\n  auto_cancel: {on_new_commit: always}\nbuild: {script: [x]}\n": "on_new_commit must be conservative, interruptible or none",
		"include: {component: a/b@1}\nbuild: {script: [x]}\n":                       "include:component is not supported",
		"build:\n  script: [x]\n  rules: [{changes: [a]}]\n":                        "changes: the changed files are not available here",
		"build:\n  script: [x]\n  retry: 3\n":                                       "max must be 0, 1 or 2",
		"build:\n  script: [x]\n  only: [main]\n  rules: [{when: always}]\n":        "rules cannot be used with only or except",
		"a: {script: [x], needs: [b]}\nb: {script: [x], needs: [a]}\n":              "needs form a cycle",
		"a: {script: [x], needs: [nope]}\n":                                         "needs nope, which is not in the pipeline",
		"a: {extends: .x, script: [x]}\n":                                           "extends: .x is not defined",
		"build:\n  script:\n    - echo FAILED: no\n":                                "line 3: script line was read as a key/value pair; quote the line",
		"build: [x]\n": "top level: unsupported keywords: build",
		"build:\n  script: [x]\n  id_tokens: {TOKEN: {}}\n":                 "id_tokens: TOKEN: aud is required",
		"build:\n  script: [x]\n  id_tokens: {1BAD: {aud: x}}\n":            `id_tokens: "1BAD" is not a valid variable name`,
		"build:\n  script: [x]\n  id_tokens: {TOKEN: {aud: x, scope: y}}\n": "TOKEN: unsupported keywords: scope",
	} {
		if _, err := Parse([]byte(in), nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q:\n got %v\nwant %q", in, err, want)
		}
	}
}

func TestResourceGroupParses(t *testing.T) {
	jobs, err := Parse([]byte("build:\n  script: [x]\n  resource_group: prod\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if jobs[0].Spec.ResourceGroup != "prod" {
		t.Fatalf("resource_group: got %q, want prod", jobs[0].Spec.ResourceGroup)
	}
}

func TestVariablesLongForm(t *testing.T) {
	jobs, err := Parse([]byte(`
variables:
  PASS: {value: "pa$$word$HOME", expand: false}
  KEEP: {value: "a$b", expand: false}
  ENV: {value: staging, options: [staging, production], description: Where to deploy}
  NOTE: {description: Fill in when running}
  PLAIN: x
inherits:
  script: [x]
overrides:
  variables: {KEEP: plain, OWN: {value: "$x", expand: false}}
  script: [x]
skips:
  inherit: {variables: false}
  script: [x]
`), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"inherits": {"KEEP", "PASS"}, "overrides": {"OWN", "PASS"}, "skips": nil}
	for _, j := range jobs {
		if !slices.Equal(j.Spec.Raw, want[j.Name]) {
			t.Errorf("%s: raw %v, want %v", j.Name, j.Spec.Raw, want[j.Name])
		}
	}
	if v := jobs[0].Variables; v["PASS"] != "pa$$word$HOME" || v["ENV"] != "staging" || v["NOTE"] != "" {
		t.Errorf("values: %v", v)
	}

	form, err := FormVariables([]byte("variables:\n  A: {value: a, description: First}\n  B: b\n  C: {value: x, options: [x, y], description: Third}\njob: {script: [x]}\n"), &Context{})
	if err != nil {
		t.Fatal(err)
	}
	if len(form) != 2 || form[0].Key != "A" || form[1].Key != "C" || !slices.Equal(form[1].Options, []string{"x", "y"}) {
		t.Errorf("form keeps file order and only described variables: %+v", form)
	}

	for yml, msg := range map[string]string{
		"variables: {A: {value: z, options: [x, y]}}":                  `value "z" must be one of its options`,
		"variables: {A: {value: x, options: x}}":                       "options must be a list",
		"variables: {A: {value: x, expand: maybe}}":                    "expand must be true or false",
		"variables: {A: {value: x, protected: true}}":                  "unsupported keywords: protected",
		"variables: {A: {options: [x, y]}}":                            `value "" must be one of its options`,
		"job: {script: [x], variables: {A: {value: z, options: [x]}}}": "must be one of its options",
	} {
		_, err := Parse([]byte(yml+"\njob2: {script: [x]}\n"), nil)
		if err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%s: error %v, want %q", yml, err, msg)
		}
	}
}

// expand: false values stay literal where gciwog itself expands variables, as on the runner.
func TestRawServerSide(t *testing.T) {
	jobs, err := Parse([]byte(`
variables:
  HOME: /root
  RAW: {value: "a$HOME", expand: false}
  TAG: {value: "$HOME", expand: false}
  REF: "x$RAW"
workflow:
  name: "run $RAW"
  rules:
    - if: $RAW == "a$HOME"
literal:
  tags: [$TAG]
  rules:
    - if: $RAW == "a$HOME"
  script: [x]
expanded:
  variables: {RAW: "a$HOME"}
  rules:
    - if: $RAW == "a/root"
  script: [x]
nested:
  tags: [$REF]
  script: [x]
`), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, j := range jobs {
		got[j.Name] = j.Tags
	}
	if len(jobs) != 3 || !slices.Equal(got["literal"], []string{"$HOME"}) || !slices.Equal(got["nested"], []string{"xa$HOME"}) {
		t.Errorf("jobs and tags: %v", got)
	}
}

func TestExpandEscapedDollar(t *testing.T) {
	if got := expand("a$$HOME", nil); got != "a$HOME" {
		t.Errorf("expand: %q", got)
	}
}

func TestIDTokensParse(t *testing.T) {
	jobs, err := Parse([]byte(`
variables: {POOL: ci}
default:
  id_tokens: {GCP: {aud: "https://iam.googleapis.com/$POOL"}}
a: {script: [x]}
b: {script: [x], id_tokens: {AWS: {aud: [sts.amazonaws.com, vault]}}}
`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := jobs[0].Spec.IDTokens; len(got) != 1 || !slices.Equal(got["GCP"], []string{"https://iam.googleapis.com/$POOL"}) {
		t.Errorf("default id_tokens, expanded only when the job starts: %v", got)
	}
	if got := jobs[1].Spec.IDTokens; len(got) != 1 || !slices.Equal(got["AWS"], []string{"sts.amazonaws.com", "vault"}) {
		t.Errorf("a job's id_tokens replace default's: %v", got)
	}
}

func TestCoverageReportMapForm(t *testing.T) {
	for _, format := range []string{"cobertura", "jacoco"} {
		jobs, err := Parse([]byte("t:\n  script: [x]\n  artifacts:\n    reports:\n      coverage_report:\n        coverage_format: "+format+"\n        path: cov/*.xml\n"), nil)
		if err != nil {
			t.Fatalf("%s: %v", format, err)
		}
		a := jobs[0].Spec.Artifacts[0]
		if a["artifact_type"] != format || a["artifact_format"] != "gzip" || a["name"] != "coverage_report" || a["paths"].([]string)[0] != "cov/*.xml" {
			t.Fatalf("%s: wrong artifact %v", format, a)
		}
	}
}

func TestCoverageReportRejectsInvalid(t *testing.T) {
	for in, want := range map[string]string{
		"coverage_format: lcov\n        path: a.xml": "coverage_format must be cobertura or jacoco",
		"path: a.xml":             "coverage_format must be cobertura or jacoco",
		"coverage_format: jacoco": "path is required",
		"coverage_format: jacoco\n        path: a\n        x: 1": "x is not supported",
	} {
		_, err := Parse([]byte("cov-job:\n  script: [x]\n  artifacts:\n    reports:\n      coverage_report:\n        "+in+"\n"), nil)
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "cov-job") {
			t.Errorf("%q:\n got %v\nwant %q naming the job", in, err, want)
		}
	}
}

func TestCoverageReportPathAndDuplicates(t *testing.T) {
	for in, want := range map[string]string{
		"coverage_report: {coverage_format: jacoco, path: [1, 2]}":                             "path: expected a list of strings",
		"coverage_report: {coverage_format: jacoco, path: ''}":                                 "path: entries must not be empty",
		"coverage_report: {coverage_format: jacoco, path: [a, '']}":                            "path: entries must not be empty",
		"coverage_report: {coverage_format: jacoco}":                                           "path is required",
		"cobertura: [a.xml]\n      coverage_report: {coverage_format: cobertura, path: b.xml}": "artifact type cobertura is already declared",
	} {
		_, err := Parse([]byte("cov-job:\n  script: [x]\n  artifacts:\n    reports:\n      "+in+"\n"), nil)
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "cov-job") {
			t.Errorf("%q:\n got %v\nwant %q naming the job", in, err, want)
		}
	}
}

func TestDefaultRetry(t *testing.T) {
	const def = "default:\n  retry: {max: 2, when: [runner_system_failure], exit_codes: [137]}\n"
	full := &Retry{Max: 2, When: []string{"runner_system_failure"}, ExitCodes: []int{137}}
	for name, c := range map[string]struct {
		yaml string
		want *Retry
	}{
		"inherited":         {def + "a: {script: [x]}\n", full},
		"integer form":      {"default: {retry: 1}\na: {script: [x]}\n", &Retry{Max: 1, When: []string{"always"}}},
		"job overrides":     {def + "a: {script: [x], retry: 1}\n", &Retry{Max: 1, When: []string{"always"}}},
		"job zero":          {def + "a: {script: [x], retry: 0}\n", &Retry{When: []string{"always"}}},
		"inherit false":     {def + "a: {script: [x], inherit: {default: false}}\n", nil},
		"inherit other key": {def + "a: {script: [x], inherit: {default: [image]}}\n", nil},
		"inherit retry":     {def + "a: {script: [x], inherit: {default: [retry]}}\n", full},
	} {
		jobs, err := Parse([]byte(c.yaml), nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := jobs[0].Spec.Retry; !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v want %+v", name, got, c.want)
		}
	}
	for in, want := range map[string]string{
		"default: {retry: 3}\na: {script: [x]}\n":              "retry: max must be 0, 1 or 2",
		"default: {retry: {when: [nope]}}\na: {script: [x]}\n": "when: nope is not a failure reason",
	} {
		if _, err := Parse([]byte(in), nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q:\n got %v\nwant %q", in, err, want)
		}
	}
}

func TestNeedsPipelineParse(t *testing.T) {
	ctx := &Context{Vars: map[string]string{"CI_PIPELINE_SOURCE": "push", "CI_COMMIT_BRANCH": "main"}, Variables: map[string]string{"PARENT_PIPELINE_ID": "42"}}
	jobs, err := Parse([]byte("a: {script: [x], needs: [{pipeline: $PARENT_PIPELINE_ID, job: build, artifacts: false, optional: true}]}\n"), ctx)
	if err != nil {
		t.Fatal(err)
	}
	n := jobs[0].Needs[0]
	if n.Pipeline != 42 || n.Job != "build" || n.Artifacts || !n.Optional {
		t.Fatalf("need: %+v", n)
	}
	for name, yml := range map[string]string{
		"without job":      "a: {script: [x], needs: [{pipeline: 42}]}",
		"not an id":        "a: {script: [x], needs: [{pipeline: $NOPE, job: b}]}",
		"current pipeline": "a: {script: [x], needs: [{pipeline: $CI_PIPELINE_ID, job: b}]}",
		"with parallel":    "a: {script: [x], needs: [{pipeline: 42, job: b, parallel: {matrix: [{X: [1]}]}}]}",
		"in trigger job":   "a: {trigger: {include: [{local: c.yml}]}, needs: [{pipeline: 42, job: b}]}",
	} {
		ctx := &Context{Vars: map[string]string{"CI_PIPELINE_SOURCE": "push", "CI_COMMIT_BRANCH": "main", "CI_PIPELINE_ID": "42"}}
		if _, err := Parse([]byte(yml), ctx); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSASTAndDASTReportsUploadRaw(t *testing.T) {
	jobs, err := Parse([]byte("t:\n  script: [x]\n  artifacts:\n    reports:\n      sast: gl-sast-report.json\n      dast: gl-dast-report.json\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[any]any{}
	for _, a := range jobs[0].Spec.Artifacts {
		got[a["artifact_type"]] = a["artifact_format"]
	}
	if got["sast"] != "raw" || got["dast"] != "raw" {
		t.Errorf("artifacts: %v", got)
	}
}
