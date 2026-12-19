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

func TestPerformanceParser(t *testing.T) {
	in := `[{"subject":"/","metrics":[{"name":"Total Score","value":72,"desiredSize":"larger"},{"name":"Transfer Size (KB)","value":"779.9","desiredSize":"smaller"}]}]`
	for _, typ := range []string{"browser_performance", "performance"} {
		p := For(typ)
		if p == nil || p.Name() != typ {
			t.Fatalf("For(%q) = %v", typ, p)
		}
		data, err := p.Parse(strings.NewReader(in))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(data)
		if string(b) != in {
			t.Errorf("%s: got %s", typ, b)
		}
		if _, err := p.Parse(strings.NewReader(`{"not":"a list"}`)); err == nil {
			t.Error("an object instead of a list should fail")
		}
	}
	if For("load_performance") != nil {
		t.Error("load_performance is a different report")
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
	for _, name := range []string{"junit", "terraform", "browser_performance", "performance", "container_scanning", "dependency_scanning"} {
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

func TestContainerScanningParser(t *testing.T) {
	input := `{"version":"15.0.0","vulnerabilities":[{"name":"openssl: overflow","description":"bad","severity":"High",
"solution":"upgrade","links":[{"name":"adv","url":"https://x.test/a"}],
"identifiers":[{"type":"cwe","name":"CWE-787","value":"787","url":"https://cwe.test/787"},{"type":"cve","value":"CVE-2024-0001"}],
"location":{"image":"alpine:3.18","dependency":{"package":{"name":"openssl"},"version":"3.1.0"}}}]}`
	data, err := For("container_scanning").Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	vs := data.(map[string]any)["vulnerabilities"].([]any)
	if len(vs) != 1 {
		t.Fatalf("want 1 vulnerability, got %d", len(vs))
	}
	v := vs[0].(map[string]any)
	if ids := v["identifiers"].([]any); len(ids) != 2 || ids[0].(map[string]any)["url"] != "https://cwe.test/787" {
		t.Errorf("identifiers = %v", ids)
	}
	if ls := v["links"].([]any); len(ls) != 1 || ls[0].(map[string]any)["url"] != "https://x.test/a" {
		t.Errorf("links = %v", ls)
	}
	for k, want := range map[string]string{"solution": "upgrade", "description": "bad", "severity": "High", "cve": "CVE-2024-0001", "package": "openssl", "version": "3.1.0", "image": "alpine:3.18"} {
		if v[k] != want {
			t.Errorf("%s = %v, want %s", k, v[k], want)
		}
	}
}

func TestContainerScanningEmpty(t *testing.T) {
	data, err := For("container_scanning").Parse(strings.NewReader(`{"vulnerabilities":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if vs := data.(map[string]any)["vulnerabilities"].([]any); len(vs) != 0 {
		t.Errorf("want none, got %v", vs)
	}
}

func TestContainerScanningNameFallback(t *testing.T) {
	input := `{"vulnerabilities":[{"severity":"Low","description":"\n  first line\nsecond"}]}`
	data, err := For("container_scanning").Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if got := data.(map[string]any)["vulnerabilities"].([]any)[0].(map[string]any)["name"]; got != "first line" {
		t.Errorf("name = %v", got)
	}
}

func TestContainerScanningCap(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"vulnerabilities":[`)
	for i := 0; i < 600; i++ {
		sev := "Low"
		if i >= 598 {
			sev = "Critical"
		}
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"severity":"` + sev + `","name":"v"}`)
	}
	b.WriteString("]}")
	data, err := For("container_scanning").Parse(strings.NewReader(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	m := data.(map[string]any)
	vs := m["vulnerabilities"].([]any)
	if len(vs) != 500 || m["total"] != float64(600) {
		t.Fatalf("got %d shown of %v", len(vs), m["total"])
	}
	if vs[0].(map[string]any)["severity"] != "Critical" {
		t.Errorf("worst findings must come first")
	}
	counts := m["counts"].(map[string]any)
	if counts["critical"] != float64(2) || counts["low"] != float64(598) {
		t.Errorf("counts = %v", counts)
	}
}

func TestJUnitEmptySuiteHasNoNullCases(t *testing.T) {
	data, err := For("junit").Parse(strings.NewReader(`<testsuites><testsuite name="pkg/none" time="0"/></testsuites>`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(data)
	if !strings.Contains(string(b), `"cases":[]`) {
		t.Fatalf("want empty cases array, got %s", b)
	}
}

func TestContainerScanningNameFallsBackToCVEThenPackage(t *testing.T) {
	input := `{"vulnerabilities":[
{"severity":"Low","identifiers":[{"type":"cve","value":"CVE-1"}],"location":{"dependency":{"package":{"name":"pkg"}}}},
{"severity":"Low","location":{"dependency":{"package":{"name":"pkg"}}}}]}`
	data, err := For("container_scanning").Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	vs := data.(map[string]any)["vulnerabilities"].([]any)
	if vs[0].(map[string]any)["name"] != "CVE-1" || vs[1].(map[string]any)["name"] != "pkg" {
		t.Errorf("names = %v, %v", vs[0], vs[1])
	}
}

func TestDependencyScanningParser(t *testing.T) {
	input := `{"version":"15.0.7","dependency_files":[{"path":"package-lock.json","package_manager":"npm","dependencies":[]}],
"vulnerabilities":[{"id":"abc","name":"Prototype pollution in lodash","severity":"High","solution":"Upgrade to 4.17.21",
"identifiers":[{"type":"gemnasium","name":"Gemnasium-1","value":"1","url":"https://gemnasium.test/1"},{"type":"cve","name":"CVE-2021-23337","value":"CVE-2021-23337"}],
"links":[{"url":"https://nvd.test/CVE-2021-23337"}],
"location":{"file":"package-lock.json","dependency":{"package":{"name":"lodash"},"version":"4.17.0","direct":true}}}]}`
	data, err := For("dependency_scanning").Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	m := data.(map[string]any)
	if m["total"] != float64(1) || m["counts"].(map[string]any)["high"] != float64(1) {
		t.Errorf("total/counts = %v %v", m["total"], m["counts"])
	}
	v := m["vulnerabilities"].([]any)[0].(map[string]any)
	for k, want := range map[string]string{"name": "Prototype pollution in lodash", "cve": "CVE-2021-23337", "package": "lodash", "version": "4.17.0", "file": "package-lock.json", "solution": "Upgrade to 4.17.21"} {
		if v[k] != want {
			t.Errorf("%s = %v, want %s", k, v[k], want)
		}
	}
	if v["image"] != nil {
		t.Errorf("image = %v, want none", v["image"])
	}
}

func TestVulnerabilityParserSkipsOtherKeysAndRejectsBadJSON(t *testing.T) {
	input := `{"scan":{"a":[1,{"b":null}]},"vulnerabilities":[{"name":"x","severity":"Low"}],"dependency_files":[{"path":"a","dependencies":[{"package":{"name":"p"}}]}],"remediations":[]}`
	data, err := For("dependency_scanning").Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if n := len(data.(map[string]any)["vulnerabilities"].([]any)); n != 1 {
		t.Errorf("want 1 finding, got %d", n)
	}
	for _, bad := range []string{``, `[]`, `{"vulnerabilities":[{"name":`, `{"vulnerabilities":{}}`} {
		if _, err := For("dependency_scanning").Parse(strings.NewReader(bad)); err == nil {
			t.Errorf("%q should fail", bad)
		}
	}
}
