package reports_test

import (
	"encoding/json"
	"strings"
	"testing"

	. "gciwog/internal/coordinator/reports"
)

const sampleJUnit = `<?xml version="1.0"?>
<testsuites>
  <testsuite name="pkg/api" time="1.23">
    <testcase name="TestGetJob" classname="api" time="0.5"/>
    <testcase name="TestListJobs" classname="api" time="0.4">
      <failure message="want 200, got 500">details here</failure>
    </testcase>
    <testcase name="TestCancel" classname="api" time="0.1">
      <skipped message="not implemented"/>
    </testcase>
  </testsuite>
</testsuites>`

func TestJUnitParser(t *testing.T) {
	p := For("junit")
	if p == nil {
		t.Fatal("For(junit) returned nil")
	}
	data, err := p.Parse(strings.NewReader(sampleJUnit))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(data)
	var suites []map[string]any
	if err := json.Unmarshal(b, &suites); err != nil {
		t.Fatal(err)
	}
	if len(suites) != 1 {
		t.Fatalf("want 1 suite, got %d", len(suites))
	}
	s := suites[0]
	if s["name"] != "pkg/api" {
		t.Errorf("suite name: %v", s["name"])
	}
	cases := s["cases"].([]any)
	if len(cases) != 3 {
		t.Fatalf("want 3 cases, got %d", len(cases))
	}
	c0 := cases[0].(map[string]any)
	if c0["status"] != "passed" {
		t.Errorf("case 0 status: %v", c0["status"])
	}
	c1 := cases[1].(map[string]any)
	if c1["status"] != "failed" {
		t.Errorf("case 1 status: %v", c1["status"])
	}
	if c1["message"] != "want 200, got 500" {
		t.Errorf("case 1 message: %v", c1["message"])
	}
	c2 := cases[2].(map[string]any)
	if c2["status"] != "skipped" {
		t.Errorf("case 2 status: %v", c2["status"])
	}
}

func TestForUnknown(t *testing.T) {
	if For("archive") != nil {
		t.Error("archive should not have a parser")
	}
	if For("sast") != nil {
		t.Error("sast should not have a parser yet")
	}
}

func TestParserNames(t *testing.T) {
	for _, name := range []string{"junit", "terraform", "dependency_scanning"} {
		p := For(name)
		if p == nil {
			t.Fatalf("For(%q) returned nil", name)
		}
		if p.Name() != name {
			t.Errorf("Name() = %q, want %q", p.Name(), name)
		}
	}
}

func TestTerraformParser(t *testing.T) {
	p := For("terraform")
	if p == nil {
		t.Fatal("For(terraform) returned nil")
	}

	input := `{"format_version":"1.2","resource_changes":[{"address":"aws_s3_bucket.b","type":"aws_s3_bucket","change":{"actions":["create"]}}]}`
	data, err := p.Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	m, ok := data.(map[string]any)
	if !ok {
		t.Fatalf("expected map, got %T", data)
	}
	if m["format_version"] != "1.2" {
		t.Errorf("format_version: %v", m["format_version"])
	}
}

func TestDependencyScanningParser(t *testing.T) {
	input := `{"vulnerabilities":[
	  {"name":"Bad regex","severity":"High","location":{"file":"package-lock.json","dependency":{"package":{"name":"lodash"},"version":"4.17.0"}},
	   "identifiers":[{"type":"gemnasium","name":"Gemnasium-1","value":"1"},{"type":"cve","name":"CVE-2021-1","value":"CVE-2021-1","url":"https://cve.example/1"}]},
	  {"severity":"Low","location":{"dependency":{"package":{"name":"x"},"version":"1"}},"identifiers":[{"type":"gemnasium","name":"G-2","url":"javascript:alert(1)"}]}]}`
	data, err := For("dependency_scanning").Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	vs := data.([]Vulnerability)
	if len(vs) != 2 {
		t.Fatalf("want 2, got %d", len(vs))
	}
	if v := vs[0]; v.Severity != "High" || v.Package != "lodash" || v.Version != "4.17.0" || v.CVE != "CVE-2021-1" || v.URL != "https://cve.example/1" {
		t.Errorf("vuln 0: %+v", v)
	}
	if vs[1].CVE != "G-2" {
		t.Errorf("vuln 1 falls back to the first identifier: %+v", vs[1])
	}
	if vs[1].URL != "" {
		t.Errorf("non-web URL must be dropped: %q", vs[1].URL)
	}
	if _, err := For("dependency_scanning").Parse(strings.NewReader("{")); err == nil {
		t.Error("invalid JSON should fail")
	}
}
