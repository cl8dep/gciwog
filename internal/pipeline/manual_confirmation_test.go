package pipeline

import (
	"strings"
	"testing"
)

func TestManualConfirmation(t *testing.T) {
	for name, tc := range map[string]struct{ yml, want string }{
		"manual":      {"j: {script: [x], when: manual, manual_confirmation: 'Deploy to prod?'}", "Deploy to prod?"},
		"rules":       {"j: {script: [x], manual_confirmation: 'Sure?', rules: [{when: manual}]}", "Sure?"},
		"not manual":  {"j: {script: [x], manual_confirmation: 'Sure?'}", ""},
		"kept as is":  {"j: {script: [x], when: manual, manual_confirmation: 'Run $CI_COMMIT_REF_NAME?'}", "Run $CI_COMMIT_REF_NAME?"},
		"stop job":    {"j: {script: [x], when: manual, manual_confirmation: 'Stop it?', environment: {name: e, action: stop}}", "Stop it?"},
		"alias":       {".t: {script: [x], manual_confirmation: &msg 'Sure?'}\nj: {script: [x], when: manual, manual_confirmation: *msg}", "Sure?"},
		"quoted text": {"j: {script: [x], when: manual, manual_confirmation: '42'}", "42"},
	} {
		jobs, err := Parse([]byte(tc.yml), nil)
		if err != nil || len(jobs) != 1 || jobs[0].Spec.ManualConfirmation != tc.want {
			t.Errorf("%s: %+v %v, want %q", name, jobs, err, tc.want)
		}
	}
}

func TestManualConfirmationRejects(t *testing.T) {
	for yml, msg := range map[string]string{
		"j: {script: [x], when: manual, manual_confirmation: [a]}":  "must be a string",
		"j: {script: [x], when: manual, manual_confirmation: 5}":    "must be a string",
		"j: {script: [x], when: manual, manual_confirmation: true}": "must be a string",
		"default: {manual_confirmation: 'Sure?'}\nj: {script: [x]}": "manual_confirmation",
	} {
		if _, err := Parse([]byte(yml), nil); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%s: got %v, want %q", yml, err, msg)
		}
	}
}
