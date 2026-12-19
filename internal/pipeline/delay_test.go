package pipeline

import (
	"strings"
	"testing"
)

func TestDelayedStartIn(t *testing.T) {
	for in, want := range map[string]int{
		"30 seconds": 30, "10 minutes": 600, "1 hour": 3600, "1 week": 604800,
		"1 second": 1, "5m": 300, "1h 30m": 5400, "2 hours and 5 minutes": 7500, "7 days": 604800,
	} {
		jobs, err := Parse([]byte("j:\n  script: [x]\n  when: delayed\n  start_in: "+in+"\n"), nil)
		if err != nil || jobs[0].When != Delayed || jobs[0].Spec.StartIn != want || jobs[0].AllowFailure {
			t.Errorf("%q: %+v %v, want %d", in, jobs[0], err, want)
		}
	}
}

func TestDelayedRejects(t *testing.T) {
	for yml, msg := range map[string]string{
		"j: {script: [x], when: delayed}":                                        "start_in is required",
		"j: {script: [x], when: delayed, start_in: soon}":                        "not a duration",
		"j: {script: [x], when: delayed, start_in: 10 fortnights}":               "unknown unit",
		"j: {script: [x], when: delayed, start_in: 0 seconds}":                   "between 1 second and 1 week",
		"j: {script: [x], when: delayed, start_in: 8 days}":                      "between 1 second and 1 week",
		"j: {script: [x], when: delayed, start_in: 1 week 1 second}":             "between 1 second and 1 week",
		"j: {script: [x], start_in: 5 minutes}":                                  "only be used with when: delayed",
		"j: {script: [x], when: manual, start_in: 5 minutes}":                    "only be used with when: delayed",
		"j: {script: [x], rules: [{when: delayed}]}":                             "start_in is required",
		"j: {script: [x], rules: [{when: delayed, start_in: 1 month and soon}]}": "not a duration",
	} {
		if _, err := Parse([]byte(yml), nil); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%s: got %v, want %q", yml, err, msg)
		}
	}
}

func TestDelayedInRules(t *testing.T) {
	jobs, err := Parse([]byte("j:\n  script: [x]\n  rules:\n    - {if: $CI_COMMIT_BRANCH == \"main\", when: delayed, start_in: 2 minutes}\n    - when: on_success\n"), &Context{Variables: map[string]string{"CI_COMMIT_BRANCH": "main"}})
	if err != nil || jobs[0].When != Delayed || jobs[0].Spec.StartIn != 120 {
		t.Fatalf("%+v %v", jobs, err)
	}
	jobs, err = Parse([]byte("j:\n  script: [x]\n  rules:\n    - {if: $CI_COMMIT_BRANCH == \"main\", when: delayed, start_in: 2 minutes}\n    - when: on_success\n"), &Context{Variables: map[string]string{"CI_COMMIT_BRANCH": "dev"}})
	if err != nil || jobs[0].When != "on_success" || jobs[0].Spec.StartIn != 0 {
		t.Fatalf("%+v %v", jobs, err)
	}
	// the job's own start_in applies to a rule that only says when: delayed
	jobs, err = Parse([]byte("j:\n  script: [x]\n  start_in: 1 hour\n  rules: [{when: delayed}]\n"), nil)
	if err != nil || jobs[0].Spec.StartIn != 3600 {
		t.Fatalf("%+v %v", jobs, err)
	}
}

func TestDelayedJobStartInIgnoredByOtherRules(t *testing.T) {
	yml := "j: {script: [x], start_in: 1 hour, rules: [{if: '$CI_COMMIT_BRANCH == \"main\"', when: delayed}, {when: on_success}]}"
	for branch, want := range map[string]int{"main": 3600, "dev": 0} {
		jobs, err := Parse([]byte(yml), &Context{Variables: map[string]string{"CI_COMMIT_BRANCH": branch}})
		if err != nil || jobs[0].Spec.StartIn != want {
			t.Errorf("%s: %+v %v", branch, jobs, err)
		}
	}
	if _, err := Parse([]byte("j: {script: [x], start_in: 1 hour, rules: [{when: on_success, start_in: 1 hour}]}"), nil); err == nil {
		t.Error("a rule's own start_in still needs delayed")
	}
}
