package pipeline

import (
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

func TestExpandEscapedDollar(t *testing.T) {
	if got := expand("a$$HOME", nil); got != "a$HOME" {
		t.Errorf("expand: %q", got)
	}
}
